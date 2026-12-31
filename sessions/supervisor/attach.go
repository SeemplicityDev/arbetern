package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/justmike1/arbetern/sessions"
)

const (
	// attachWait covers the largest file over a slow link, and the gateway taking it on to where the session answers.
	attachWait = 40 * time.Minute
	// attachAskWait is how long the gateway has to refuse a file before its body is sent anyway.
	attachAskWait = 20 * time.Second
)

func refusalIn(raw []byte) string {
	var problem struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &problem)
	return problem.Error
}

// AttachFile hands a file of the pod over through the gateway; refusal is the gateway's reason for not taking it.
func AttachFile(ctx context.Context, gatewayURL, token, file string) (out sessions.AttachResponse, refusal string, err error) {
	f, err := os.Open(file)
	if err != nil {
		return out, "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	switch {
	case err != nil:
		return out, "", err
	case !info.Mode().IsRegular():
		return out, "", fmt.Errorf("%s is not a file: hand over files, and archive a folder first", file)
	}
	ctx, cancel := context.WithTimeout(ctx, attachWait)
	defer cancel()
	target := strings.TrimRight(gatewayURL, "/") + sessions.PathAttachments + "/" + url.PathEscape(filepath.Base(file))
	// Only the bytes the file had when it was measured go out, so one that is still growing is taken as it stood.
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, io.NewSectionReader(f, 0, info.Size()))
	if err != nil {
		return out, "", err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	// A gateway that refuses a file hangs up without reading it, which a client still sending the body sees as a
	// broken connection and not as the refusal. So the body waits for the gateway's go-ahead.
	req.Header.Set("Expect", "100-continue")
	transport := directTransport()
	transport.ExpectContinueTimeout = attachAskWait
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return out, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, "", err
	}
	if resp.StatusCode != http.StatusOK {
		switch reason := refusalIn(raw); {
		case reason == "":
			return out, "", &statusError{resp.StatusCode}
		case resp.StatusCode/100 == 4:
			return out, reason, nil
		default:
			return out, "", errors.New(reason)
		}
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, "", fmt.Errorf("decode the gateway's answer: %w", err)
	}
	return out, "", nil
}
