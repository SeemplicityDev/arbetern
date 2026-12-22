package llm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Model providers a deployment can send model calls to.
const (
	ProviderAnthropic  = "anthropic"
	ProviderDatabricks = "databricks"
)

const (
	anthropicURL = "https://api.anthropic.com"
	// A workspace's AI Gateway serves the Anthropic Messages API and an OpenAI-compatible API under these paths.
	databricksMessagesPath = "/ai-gateway/anthropic"
	databricksChatPath     = "/ai-gateway/mlflow"
	// databricksModelPrefix names the models Databricks registers in Unity Catalog: system.ai.<model ID>.
	databricksModelPrefix = "system.ai."
	// databricksEndpointPrefix starts the name of a pay-per-token endpoint, which is called as it is.
	databricksEndpointPrefix = "databricks-"
)

// Provider serves models through the Anthropic Messages API and, where it has one, an OpenAI-compatible API.
type Provider interface {
	Name() string
	// URL is the base an API's paths (/v1/messages, …) go under; nil when the provider does not serve the API.
	URL(api string) *url.URL
	// Field returns a top-level request field as the provider takes it; ok is false when it goes unchanged.
	Field(name string, value json.RawMessage) (adapted json.RawMessage, ok bool)
	// PriceName is the name price tables list the provider's model under.
	PriceName(model string) string
	// Authorize sets the provider's credentials on an outgoing request.
	Authorize(ctx context.Context, h http.Header) error
	// AcceptsBetas reports whether anthropic-beta flags may reach the provider.
	AcceptsBetas() bool
	// Models lists the models the provider serves the account.
	Models(ctx context.Context) ([]Listing, error)
}

type anthropicAPI struct {
	base *url.URL
	key  string
}

// NewAnthropic calls the Anthropic API, or the Anthropic-compatible endpoint at baseURL, with an API key.
func NewAnthropic(apiKey, baseURL string) (Provider, error) {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, errors.New("the Anthropic provider needs an API key")
	}
	base, err := providerURL(cmp.Or(strings.TrimSpace(baseURL), anthropicURL))
	if err != nil {
		return nil, err
	}
	return anthropicAPI{base: base, key: key}, nil
}

func (a anthropicAPI) Name() string       { return ProviderAnthropic }
func (a anthropicAPI) AcceptsBetas() bool { return true }

func (a anthropicAPI) URL(api string) *url.URL {
	if api != APIMessages {
		return nil
	}
	return a.base
}

func (a anthropicAPI) Field(string, json.RawMessage) (json.RawMessage, bool) { return nil, false }
func (a anthropicAPI) PriceName(model string) string                         { return model }

func (a anthropicAPI) Authorize(_ context.Context, h http.Header) error {
	h.Set("X-Api-Key", a.key)
	return nil
}

type databricksAPI struct {
	workspace *url.URL
	bases     map[string]*url.URL
	host      string
	prefix    string
	token     func(ctx context.Context, host string) (string, error)
}

// NewDatabricks calls the models of the workspace at host through its AI Gateway, with a bearer token from token.
func NewDatabricks(host, modelPrefix string, token func(ctx context.Context, host string) (string, error)) (Provider, error) {
	if token == nil {
		return nil, errors.New("the Databricks provider needs the workspace's service principal")
	}
	workspace, err := providerURL(host)
	if err != nil {
		return nil, err
	}
	bases := map[string]*url.URL{APIMessages: under(workspace, databricksMessagesPath), APIChat: under(workspace, databricksChatPath)}
	return databricksAPI{workspace: workspace, bases: bases, host: host, prefix: cmp.Or(strings.TrimSpace(modelPrefix), databricksModelPrefix), token: token}, nil
}

func (d databricksAPI) Name() string            { return ProviderDatabricks }
func (d databricksAPI) URL(api string) *url.URL { return d.bases[api] }

func (d databricksAPI) named(id string) string {
	if strings.HasPrefix(id, d.prefix) || strings.HasPrefix(id, databricksEndpointPrefix) {
		return id
	}
	return d.prefix + id
}

func (d databricksAPI) PriceName(model string) string {
	return ProviderDatabricks + "/" + d.named(model)
}

func (d databricksAPI) Field(name string, value json.RawMessage) (json.RawMessage, bool) {
	switch name {
	case "model":
		var id string
		if json.Unmarshal(value, &id) != nil || d.named(id) == id {
			return nil, false
		}
		named, err := json.Marshal(d.named(id))
		return named, err == nil
	case "thinking":
		// Databricks rejects every thinking key it does not document, such as the block_binding the session engine sends.
		return onlyKeys(value, "type", "budget_tokens")
	}
	return nil, false
}

// onlyKeys keeps only the listed keys of an object; ok is false when nothing was dropped.
func onlyKeys(value json.RawMessage, keep ...string) (json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(value, &obj) != nil || obj == nil {
		return nil, false
	}
	n := len(obj)
	maps.DeleteFunc(obj, func(k string, _ json.RawMessage) bool { return !slices.Contains(keep, k) })
	if len(obj) == n {
		return nil, false
	}
	kept, err := json.Marshal(obj)
	return kept, err == nil
}

// Databricks documents the generally available Messages API only, so no beta flag is sent there.
func (d databricksAPI) AcceptsBetas() bool { return false }

func (d databricksAPI) Authorize(ctx context.Context, h http.Header) error {
	tok, err := d.token(ctx, d.host)
	if err != nil {
		return err
	}
	h.Set("Authorization", "Bearer "+tok)
	return nil
}

// under returns the URL of a path below a base from providerURL, which ends without a slash.
func under(base *url.URL, path string) *url.URL {
	u := *base
	u.Path += path
	return &u
}

func providerURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the model provider's URL must be an http(s) URL without credentials or a query")
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host, Path: strings.TrimSuffix(u.Path, "/")}, nil
}
