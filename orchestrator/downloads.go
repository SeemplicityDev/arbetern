package orchestrator

import (
	"context"

	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/downloads"
	"github.com/justmike1/arbetern/gateway"
	"github.com/justmike1/arbetern/instructions"
	"github.com/justmike1/arbetern/integrations/aws"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/sensitive"
)

// sessionDownloads is what the commands of code sessions may download through the gateway; nil when no host is listed.
func sessionDownloads(ctx context.Context, c *config.Config, sens sensitive.Classifier) (*gateway.Downloads, error) {
	hosts, err := downloads.ParseHosts(c.Runtime.DownloadHosts)
	if err != nil || hosts.Empty() {
		return nil, err
	}
	creds, err := downloads.ParseCredentials(c.DownloadCredentials)
	if err != nil {
		return nil, err
	}
	// A CodeArtifact repository takes a token of the pod's own AWS identity, unless the deployment gave the host a credential.
	for _, host := range hosts.Names() {
		if creds[host] != nil {
			continue
		}
		switch repo, ok, err := aws.NewCodeArtifact(ctx, host); {
		case err != nil:
			logger.Warn("downloads from a host go without a credential", logs.TargetAttr(host), logs.ErrAttr(err))
		case ok:
			creds[host] = repo
		}
	}
	return &gateway.Downloads{
		Hosts: hosts, Credentials: creds, Sensitive: sens != nil && sens.Sensitive(downloads.Integration),
		Note: instructions.Downloads(hosts.Names()),
	}, nil
}
