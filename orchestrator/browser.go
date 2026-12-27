package orchestrator

import (
	"github.com/justmike1/arbetern/browser"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/gateway"
	"github.com/justmike1/arbetern/instructions"
	"github.com/justmike1/arbetern/integrations/cognito"
	"github.com/justmike1/arbetern/internal/sensitive"
)

// sessionBrowser is the browser code sessions drive through the gateway; nil when no host is listed.
func sessionBrowser(c *config.Config, sens sensitive.Classifier) (*gateway.Browser, error) {
	r := c.Runtime
	hosts, err := browser.ParseHosts(r.BrowserHosts)
	if err != nil || hosts.Empty() {
		return nil, err
	}
	b := &gateway.Browser{Hosts: hosts, Sensitive: sens != nil && sens.Sensitive(browser.Integration)}
	if r.BrowserLoginOrigin != "" {
		pool, err := cognito.New(r.BrowserLoginPool, r.BrowserLoginClient)
		if err != nil {
			return nil, err
		}
		login, err := browser.NewAmplify(r.BrowserLoginOrigin, pool, r.BrowserLoginUsername, c.BrowserLoginPassword)
		if err != nil {
			return nil, err
		}
		b.Login = login
	}
	b.Note = instructions.Browser(hosts.Names(), r.BrowserLoginOrigin)
	return b, nil
}
