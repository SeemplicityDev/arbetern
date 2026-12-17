package aws

import (
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"sync"
	"time"

	awsv2 "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/codeartifact"
)

const (
	codeArtifactTokenLife = time.Hour
	// A token is replaced while it still has this long to live, so a download that starts with it also ends with it.
	codeArtifactRenew = 10 * time.Minute
)

// A repository endpoint is <domain>-<owner account>.d.codeartifact.<region>.amazonaws.com.
var codeArtifactHost = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*[a-z0-9])-([0-9]{12})\.d\.codeartifact\.([a-z0-9-]+)\.amazonaws\.com$`)

// CodeArtifact signs requests to the package repositories of one CodeArtifact domain, as the pod's own AWS identity.
type CodeArtifact struct {
	token func(ctx context.Context) (string, time.Time, error)
	now   func() time.Time

	mu      sync.Mutex
	header  string
	expires time.Time
}

// NewCodeArtifact returns the credential for host, and false when host is not a CodeArtifact repository endpoint.
func NewCodeArtifact(ctx context.Context, host string) (*CodeArtifact, bool, error) {
	m := codeArtifactHost.FindStringSubmatch(host)
	if m == nil {
		return nil, false, nil
	}
	domain, owner, region := m[1], m[2], m[3]
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, true, fmt.Errorf("load AWS config: %w", err)
	}
	client := codeartifact.NewFromConfig(cfg)
	return &CodeArtifact{now: time.Now, token: func(ctx context.Context) (string, time.Time, error) {
		out, err := client.GetAuthorizationToken(ctx, &codeartifact.GetAuthorizationTokenInput{
			Domain: awsv2.String(domain), DomainOwner: awsv2.String(owner), DurationSeconds: awsv2.Int64(int64(codeArtifactTokenLife / time.Second)),
		})
		if err != nil {
			return "", time.Time{}, err
		}
		return awsv2.ToString(out.AuthorizationToken), awsv2.ToTime(out.Expiration), nil
	}}, true, nil
}

// Authorization returns the header a repository of the domain accepts, with a token that is not about to run out.
func (c *CodeArtifact) Authorization(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.header != "" && c.expires.Sub(c.now()) > codeArtifactRenew {
		return c.header, nil
	}
	token, expires, err := c.token(ctx)
	if err != nil {
		return "", fmt.Errorf("CodeArtifact authorization token: %w", err)
	}
	if token == "" {
		return "", fmt.Errorf("CodeArtifact returned no authorization token")
	}
	c.header, c.expires = "Basic "+base64.StdEncoding.EncodeToString([]byte("aws:"+token)), expires
	return c.header, nil
}
