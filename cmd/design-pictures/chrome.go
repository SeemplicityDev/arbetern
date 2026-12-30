package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/gorilla/websocket"
)

var installed = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}

type chrome struct {
	ctx     context.Context
	process *exec.Cmd
	profile string
	address string
}

func startChrome(ctx context.Context, program, host, address string) (*chrome, error) {
	for _, known := range installed {
		if program == "" {
			program, _ = exec.LookPath(known)
		}
	}
	if program == "" {
		return nil, errors.New("no Chrome is installed where one is expected: name it with -chrome")
	}
	profile, err := os.MkdirTemp("", "design-pictures-")
	if err != nil {
		return nil, err
	}
	c := &chrome{ctx: ctx, profile: profile}
	// Drawing without the graphics card, in one colour profile, gives the same pixels on every run.
	c.process = exec.CommandContext(ctx, program, "--headless=new", "--disable-gpu", "--force-color-profile=srgb", "--hide-scrollbars",
		"--host-resolver-rules=MAP "+host+":443 "+address, "--ignore-certificate-errors",
		"--remote-debugging-port=0", "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check", "about:blank")
	said, err := c.process.StderrPipe()
	if err == nil {
		err = c.process.Start()
	}
	if err != nil {
		_ = os.RemoveAll(profile)
		return nil, err
	}
	lines := bufio.NewScanner(said)
	for lines.Scan() {
		if address, found := strings.CutPrefix(lines.Text(), "DevTools listening on "); found {
			c.address = address
			go func() { _, _ = io.Copy(io.Discard, said) }()
			return c, nil
		}
	}
	c.close()
	return nil, fmt.Errorf("%s ended before it could be used", program)
}

func (c *chrome) close() {
	if t, err := c.open(); err == nil {
		_ = t.call("Browser.close", nil, nil)
		_ = t.conn.Close()
	} else {
		_ = c.process.Process.Kill()
	}
	_ = c.process.Wait()
	_ = os.RemoveAll(c.profile)
}

type params map[string]any

type tab struct {
	conn    *websocket.Conn
	session string
	calls   int
	release func() bool
}

func (c *chrome) open() (*tab, error) {
	conn, _, err := websocket.DefaultDialer.DialContext(c.ctx, c.address, nil)
	if err != nil {
		return nil, err
	}
	t := &tab{conn: conn, release: context.AfterFunc(c.ctx, func() { _ = conn.Close() })}
	var storage struct{ BrowserContextID string }
	var target struct{ TargetID string }
	var attached struct{ SessionID string }
	err = t.call("Target.createBrowserContext", params{"disposeOnDetach": true}, &storage)
	if err == nil {
		err = t.call("Target.createTarget", params{"url": "about:blank", "browserContextId": storage.BrowserContextID}, &target)
	}
	if err == nil {
		err = t.call("Target.attachToTarget", params{"targetId": target.TargetID, "flatten": true}, &attached)
	}
	if err != nil {
		t.close()
		return nil, err
	}
	t.session = attached.SessionID
	return t, nil
}

func (t *tab) close() {
	t.release()
	_ = t.conn.Close()
}

func (t *tab) call(method string, with params, answer any) error {
	t.calls++
	if err := t.conn.WriteJSON(params{"id": t.calls, "sessionId": t.session, "method": method, "params": with}); err != nil {
		return err
	}
	for {
		var said struct {
			ID     int
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if err := t.conn.ReadJSON(&said); err != nil {
			return err
		}
		switch {
		case said.ID != t.calls:
		case said.Error != nil:
			return fmt.Errorf("%s: %s", method, said.Error.Message)
		case answer == nil:
			return nil
		default:
			return json.Unmarshal(said.Result, answer)
		}
	}
}

func (t *tab) evaluate(script string, value any) error {
	var said struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct {
			Text      string
			Exception struct{ Description string }
		}
	}
	if err := t.call("Runtime.evaluate", params{"expression": script, "awaitPromise": true, "returnByValue": true}, &said); err != nil {
		return err
	}
	if failed := said.ExceptionDetails; failed != nil {
		what, _, _ := strings.Cut(failed.Exception.Description, "\n")
		return errors.New(strings.TrimSpace(failed.Text + " " + what))
	}
	return json.Unmarshal(said.Result.Value, value)
}
