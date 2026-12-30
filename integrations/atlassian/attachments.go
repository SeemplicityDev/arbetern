package atlassian

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/text"
)

// uploadClient has no deadline of its own: a file takes as long as the caller's context gives it.
var uploadClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Attachment is a file Jira stored on an issue.
type Attachment struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
}

// AddAttachments attaches files to a Jira issue, all in one request.
func (c *Client) AddAttachments(ctx context.Context, issueKey string, files []httpx.File) ([]Attachment, error) {
	if strings.TrimSpace(issueKey) == "" {
		return nil, fmt.Errorf("issue key is required")
	}
	raw, err := c.upload(ctx, c.baseURL+"/rest/api/3/issue/"+url.PathEscape(issueKey)+"/attachments", "no-check", nil, files)
	if err != nil {
		return nil, err
	}
	var out []Attachment
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}
	return out, nil
}

// AttachToPage attaches files to a Confluence page, all in one request.
func (c *Client) AttachToPage(ctx context.Context, pageID string, files []httpx.File) error {
	if strings.TrimSpace(pageID) == "" {
		return fmt.Errorf("page id is required")
	}
	_, err := c.upload(ctx, c.confluenceBaseURL()+"/rest/api/content/"+url.PathEscape(pageID)+"/child/attachment", "nocheck", [][2]string{{"minorEdit", "true"}}, files)
	return err
}

// Both products refuse a multipart request that lacks X-Atlassian-Token, and each spells the value its own way.
func (c *Client) upload(ctx context.Context, endpoint, token string, fields [][2]string, files []httpx.File) ([]byte, error) {
	body, contentType, length, err := httpx.Form(fields, "file", files)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, io.NopCloser(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.ContentLength = length
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Atlassian-Token", token)
	if err := c.authRequest(req); err != nil {
		return nil, fmt.Errorf("auth request: %w", err)
	}
	resp, err := uploadClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &UploadError{Status: resp.StatusCode, body: raw}
	}
	return raw, nil
}

// UploadError is a refused attachment; Error is model-facing.
type UploadError struct {
	Status int
	body   []byte
}

func (e *UploadError) Error() string {
	switch e.Status {
	case http.StatusRequestEntityTooLarge:
		return "the site takes no attachment of this size, or the item already holds as many as it may (HTTP 413)"
	case http.StatusForbidden:
		return "arbetern's Atlassian account may not add attachments there, or attachments are turned off (HTTP 403)"
	case http.StatusNotFound:
		return "the item was not found, arbetern's Atlassian account may not see it, or the file is larger than the site takes (HTTP 404)"
	}
	return fmt.Sprintf("HTTP %d: %s", e.Status, text.Truncate(jiraErrorText(e.body), 300))
}
