package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/httpx"
)

const (
	anthropicVersion = "2023-06-01"
	// A workspace lists the model services of a schema, and its serving endpoints, under these paths.
	databricksServicesPath  = "/api/2.1/unity-catalog/model-services"
	databricksEndpointsPath = "/api/2.0/serving-endpoints"

	listPageSize = 1000
	listPages    = 20
	listBodyMax  = 8 << 20
	errorBodyMax = 4 << 10
	// The provider that translates the Messages API for other families takes no smaller output limit.
	checkMaxTokens = 16
)

var providerClient = &http.Client{Timeout: time.Minute}

// Listing is a model as its provider lists it for the account.
type Listing struct {
	// ID is the model's ID without the provider's prefix.
	ID     string
	Name   string
	Family string
	// Context and Output are the model's token limits; zero when the provider does not give them.
	Context, Output int
}

// errRefused marks a model the provider will not run for the account.
var errRefused = errors.New("refused")

func (a anthropicAPI) Models(ctx context.Context) ([]Listing, error) {
	var out []Listing
	query := url.Values{"limit": {strconv.Itoa(listPageSize)}}
	for range listPages {
		var page struct {
			Data []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
				Line        any    `json:"line"`
				Lifecycle   any    `json:"lifecycle"`
				MaxInput    int    `json:"max_input_tokens"`
				MaxOutput   int    `json:"max_tokens"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := providerGet(ctx, a, under(a.base, "/v1/models"), query, http.Header{"Anthropic-Version": {anthropicVersion}}, &page); err != nil {
			return nil, err
		}
		for _, m := range page.Data {
			if m.ID == "" || m.Lifecycle == "retired" {
				continue
			}
			l := Listing{ID: m.ID, Name: m.DisplayName, Family: Family(m.ID), Context: m.MaxInput, Output: m.MaxOutput}
			// The line is the provider's own word on the family; the ID is kept where it says more, as for a variant of a line.
			line, _ := m.Line.(string)
			if line = strings.ToLower(strings.TrimSpace(line)); line != "" && !strings.HasPrefix(l.Family+"-", claudeFamily+"-"+line+"-") {
				l.Family = claudeFamily + "-" + line
			}
			out = append(out, l)
		}
		if !page.HasMore || page.LastID == "" {
			break
		}
		query.Set("after_id", page.LastID)
	}
	return out, nil
}

func (d databricksAPI) Models(ctx context.Context) ([]Listing, error) {
	var out []Listing
	add := func(name string) {
		if id, ok := strings.CutPrefix(name, d.prefix); ok && id != "" {
			out = append(out, Listing{ID: id, Family: Family(id)})
		}
	}
	if d.prefix == databricksEndpointPrefix {
		var page struct {
			Endpoints []struct {
				Name string `json:"name"`
			} `json:"endpoints"`
		}
		if err := providerGet(ctx, d, under(d.workspace, databricksEndpointsPath), nil, nil, &page); err != nil {
			return nil, err
		}
		for _, e := range page.Endpoints {
			add(e.Name)
		}
		return out, nil
	}
	query := url.Values{"parent": {"schemas/" + strings.TrimSuffix(d.prefix, ".")}, "page_size": {strconv.Itoa(listPageSize)}}
	for range listPages {
		var page struct {
			Services []struct {
				Name string `json:"name"`
			} `json:"model_services"`
			Next string `json:"next_page_token"`
		}
		if err := providerGet(ctx, d, under(d.workspace, databricksServicesPath), query, nil, &page); err != nil {
			return nil, err
		}
		for _, s := range page.Services {
			add(strings.TrimPrefix(s.Name, "model-services/"))
		}
		if page.Next == "" {
			break
		}
		query.Set("page_token", page.Next)
	}
	return out, nil
}

func providerGet(ctx context.Context, p Provider, target *url.URL, query url.Values, header http.Header, into any) error {
	u := *target
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	maps.Copy(req.Header, header)
	status, body, err := providerDo(ctx, p, req, listBodyMax)
	switch {
	case err != nil:
		return fmt.Errorf("GET %s: %w", target.Path, err)
	case status != http.StatusOK:
		return fmt.Errorf("GET %s: HTTP %d: %s", target.Path, status, errorLine(body))
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("GET %s: %w", target.Path, err)
	}
	return nil
}

func providerDo(ctx context.Context, p Provider, req *http.Request, limit int64) (status int, body []byte, err error) {
	if err := p.Authorize(ctx, req.Header); err != nil {
		return 0, nil, err
	}
	resp, err := providerClient.Do(req)
	if err != nil {
		// A *url.Error repeats the whole URL, the provider's host included.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(resp.Body, limit))
	return resp.StatusCode, body, err
}

func errorLine(body []byte) string {
	if len(body) > errorBodyMax {
		body = body[:errorBodyMax]
	}
	return strings.Join(strings.Fields(extractAPIErrorMessage(body)), " ")
}

// check sends the smallest request the model's API takes. A model can be listed and still not run: the account lacks
// what it requires, or the region does not serve it. errRefused marks that; any other error leaves it open.
func check(ctx context.Context, p Provider, m Model) error {
	base := p.URL(m.API)
	if base == nil {
		return fmt.Errorf("%w: the %s provider does not serve the %s API", errRefused, p.Name(), m.API)
	}
	fields := map[string]any{"model": m.ID, "messages": []map[string]string{{"role": "user", "content": "Hi"}}}
	path := "/v1/chat/completions"
	if m.API == APIMessages {
		path, fields["max_tokens"] = "/v1/messages", checkMaxTokens
	}
	body := map[string]json.RawMessage{}
	for name, value := range fields {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if adapted, ok := p.Field(name, raw); ok {
			raw = adapted
		}
		body[name] = raw
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, under(base, path).String(), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if m.API == APIMessages {
		req.Header.Set("Anthropic-Version", anthropicVersion)
	}
	status, answer, err := providerDo(ctx, p, req, errorBodyMax)
	switch {
	case err != nil:
		return err
	case status >= 200 && status < 300:
		return nil
	case status >= 400 && status < 500 && status != http.StatusRequestTimeout && !httpx.RetryableStatus(status):
		return fmt.Errorf("%w: HTTP %d: %s", errRefused, status, errorLine(answer))
	}
	return fmt.Errorf("HTTP %d: %s", status, errorLine(answer))
}
