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
	// databricksPath is where a workspace's AI Gateway serves the Anthropic Messages API.
	databricksPath = "/ai-gateway/anthropic"
	// databricksModelPrefix names the Claude models Databricks registers in Unity Catalog: system.ai.<model ID>.
	databricksModelPrefix = "system.ai."
)

// Provider serves Claude models through the Anthropic Messages API.
type Provider interface {
	Name() string
	// URL is the base the Messages API paths (/v1/messages, …) go under.
	URL() *url.URL
	// Field returns a top-level request field as the provider takes it; ok is false when it goes unchanged.
	Field(name string, value json.RawMessage) (adapted json.RawMessage, ok bool)
	// Authorize sets the provider's credentials on an outgoing request.
	Authorize(ctx context.Context, h http.Header) error
	// AcceptsBetas reports whether anthropic-beta flags may reach the provider.
	AcceptsBetas() bool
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
func (a anthropicAPI) URL() *url.URL      { return a.base }
func (a anthropicAPI) AcceptsBetas() bool { return true }

func (a anthropicAPI) Field(string, json.RawMessage) (json.RawMessage, bool) { return nil, false }

func (a anthropicAPI) Authorize(_ context.Context, h http.Header) error {
	h.Set("X-Api-Key", a.key)
	return nil
}

type databricksAPI struct {
	base   *url.URL
	host   string
	prefix string
	token  func(ctx context.Context, host string) (string, error)
}

// NewDatabricks calls the Claude models of the workspace at host through its AI Gateway, with a bearer token from token.
func NewDatabricks(host, modelPrefix string, token func(ctx context.Context, host string) (string, error)) (Provider, error) {
	if token == nil {
		return nil, errors.New("the Databricks provider needs the workspace's service principal")
	}
	base, err := providerURL(host + databricksPath)
	if err != nil {
		return nil, err
	}
	return databricksAPI{base: base, host: host, prefix: cmp.Or(strings.TrimSpace(modelPrefix), databricksModelPrefix), token: token}, nil
}

func (d databricksAPI) Name() string  { return ProviderDatabricks }
func (d databricksAPI) URL() *url.URL { return d.base }

func (d databricksAPI) Field(name string, value json.RawMessage) (json.RawMessage, bool) {
	switch name {
	case "model":
		var id string
		if json.Unmarshal(value, &id) != nil || strings.HasPrefix(id, d.prefix) {
			return nil, false
		}
		named, err := json.Marshal(d.prefix + id)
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

func providerURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the model provider's URL must be an http(s) URL without credentials or a query")
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host, Path: strings.TrimSuffix(u.Path, "/")}, nil
}
