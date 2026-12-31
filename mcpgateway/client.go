package mcpgateway

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/justmike1/arbetern/internal/text"
)

const (
	methodInitialize = "initialize"

	maxClientName    = 60
	maxClientVersion = 30
	maxHandle        = 1024

	unnamedClient = "Unnamed client"
)

// Client is an MCP client as it names itself, which nothing proves: it is for display only.
type Client struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

func (c Client) String() string { return strings.TrimSpace(c.Name + " " + c.Version) }

type implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

func (i implementation) client() Client {
	return Client{Name: plain(cmp.Or(i.Title, i.Name), maxClientName), Version: plain(i.Version, maxClientVersion)}
}

// Format characters are not seen but change how the text around them reads, which an administrator goes by.
func plain(s string, max int) string {
	return text.OneLine(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s), max)
}

// The current protocol names the client in every request. The ones before it do so only in the first, whose answer
// therefore gives the client a session id that carries its name.
func clientOf(body []byte, handle string) (c Client, starts bool) {
	var m struct {
		Method string `json:"method"`
		Params struct {
			ClientInfo implementation `json:"clientInfo"`
			Meta       struct {
				ClientInfo implementation `json:"io.modelcontextprotocol/clientInfo"`
			} `json:"_meta"`
		} `json:"params"`
	}
	_ = json.Unmarshal(body, &m)
	starts = m.Method == methodInitialize
	c = cmp.Or(m.Params.Meta.ClientInfo.client(), m.Params.ClientInfo.client())
	if c.Name == "" && !starts {
		c = readHandle(handle)
	}
	if c.Name == "" {
		c.Name = unnamedClient
	}
	return c, starts
}

type sessionHandle struct {
	Client
	ID string `json:"id"`
}

func (c Client) handle() string {
	body, err := json.Marshal(sessionHandle{Client: c, ID: rand.Text()})
	if err != nil {
		return rand.Text()
	}
	return base64.RawURLEncoding.EncodeToString(body)
}

func readHandle(handle string) Client {
	if len(handle) > maxHandle {
		return Client{}
	}
	body, err := base64.RawURLEncoding.DecodeString(handle)
	if err != nil {
		return Client{}
	}
	var h sessionHandle
	_ = json.Unmarshal(body, &h)
	return implementation{Name: h.Name, Version: h.Version}.client()
}
