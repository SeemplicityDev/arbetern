package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	awsv2 "github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
)

type bedrockConfig struct {
	region string
	apiKey string
	creds  awsv2.CredentialsProvider
	signer *v4.Signer
}

// newBedrockConfig probes the credentials at construction, so a misconfiguration shows at startup rather than on the first call.
func newBedrockConfig(ctx context.Context, region, apiKey string) (*bedrockConfig, error) {
	bc := &bedrockConfig{region: region, apiKey: strings.TrimSpace(apiKey)}
	if bc.apiKey == "" {
		awsCfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
		if err != nil {
			return nil, fmt.Errorf("load AWS config: %w", err)
		}
		if _, err := awsCfg.Credentials.Retrieve(ctx); err != nil {
			return nil, fmt.Errorf("resolve AWS credentials: %w", err)
		}
		bc.creds = awsCfg.Credentials
		bc.signer = v4.NewSigner()
	}
	return bc, nil
}

func (bc *bedrockConfig) authorize(ctx context.Context, r *http.Request, body []byte) error {
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	if bc.apiKey != "" {
		r.Header.Set("Authorization", "Bearer "+bc.apiKey)
		return nil
	}
	creds, err := bc.creds.Retrieve(ctx)
	if err != nil {
		return fmt.Errorf("resolve AWS credentials: %w", err)
	}
	sum := sha256.Sum256(body)
	return bc.signer.SignHTTP(ctx, creds, r, hex.EncodeToString(sum[:]), "bedrock", bc.region, time.Now())
}

func (bc *bedrockConfig) invokeURL(model string) string {
	return fmt.Sprintf("https://bedrock-runtime.%s.amazonaws.com/model/%s/invoke", bc.region, url.PathEscape(model))
}
