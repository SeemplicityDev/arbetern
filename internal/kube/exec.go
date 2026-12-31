package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Each message of the protocol starts with the number of the stream it belongs to. It has no way to say that standard input is over.
const (
	execProtocol = "v4.channel.k8s.io"
	execStdin    = 0
	execStdout   = 1
	execStderr   = 2
	execStatus   = 3
)

const (
	execHandshake = 20 * time.Second
	execChunk     = 32 << 10
	execPing      = 20 * time.Second
	execSilence   = 3 * execPing
)

// ExitError is a command that ran and did not succeed.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("the command ended with exit code %d", e.Code) }

// Exec is a command to run in a container, without a terminal.
type Exec struct {
	Container string
	Command   []string
	// Stdin is sent as the command starts. Its end is not passed on: the command's input stays open until the call is over.
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

// Exec runs a command in a running pod, as kubectl exec does, until the command or ctx ends.
func (c *Client) Exec(ctx context.Context, namespace, pod string, e Exec) error {
	op := "exec in pod " + pod
	conn, err := c.dialExec(ctx, op, namespace, pod, e)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	alive := func(string) error { return conn.SetReadDeadline(time.Now().Add(execSilence)) }
	conn.SetPongHandler(alive)
	done := make(chan struct{})
	defer close(done)
	go keepAlive(conn, done)
	go sendInput(conn, e.Stdin)

	for {
		_ = alive("")
		_, msg, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%s: the connection ended before the command did: %w", op, CallError("read", err))
		}
		if len(msg) < 2 {
			continue
		}
		switch data := msg[1:]; msg[0] {
		case execStdout:
			_, err = e.Stdout.Write(data)
		case execStderr:
			_, err = e.Stderr.Write(data)
		case execStatus:
			return execResult(op, data)
		}
		if err != nil {
			return err
		}
	}
}

func (c *Client) dialExec(ctx context.Context, op, namespace, pod string, e Exec) (*websocket.Conn, error) {
	token, err := c.token()
	if err != nil {
		return nil, err
	}
	query := url.Values{"container": {e.Container}, "command": e.Command, "stdin": {"true"}, "stdout": {"true"}, "stderr": {"true"}}
	target := "wss" + strings.TrimPrefix(c.base, "https") + "/api/v1/namespaces/" + url.PathEscape(namespace) + "/pods/" + url.PathEscape(pod) + "/exec?" + query.Encode()
	dialer := websocket.Dialer{
		TLSClientConfig: c.tls, Subprotocols: []string{execProtocol}, HandshakeTimeout: execHandshake,
		// The API server takes each frame for a message of its own, so one that is split over frames loses all but its first.
		WriteBufferSize: 1 + execChunk,
	}
	conn, resp, err := dialer.DialContext(ctx, target, http.Header{"Authorization": {"Bearer " + token}, "User-Agent": {c.userAgent}})
	switch {
	case err == nil:
		return conn, nil
	case resp == nil:
		return nil, CallError(op, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	return nil, StatusError(op, resp.StatusCode, body)
}

func keepAlive(conn *websocket.Conn, done <-chan struct{}) {
	t := time.NewTicker(execPing)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(execPing)) != nil {
				return
			}
		}
	}
}

func sendInput(conn *websocket.Conn, in io.Reader) {
	if in == nil {
		return
	}
	buf := make([]byte, 1+execChunk)
	buf[0] = execStdin
	for {
		n, err := in.Read(buf[1:])
		if n > 0 && conn.WriteMessage(websocket.BinaryMessage, buf[:1+n]) != nil {
			return
		}
		if err != nil {
			return
		}
	}
}

func execResult(op string, raw []byte) error {
	var status struct {
		Status  string `json:"status"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
		Details struct {
			Causes []struct {
				Reason  string `json:"reason"`
				Message string `json:"message"`
			} `json:"causes"`
		} `json:"details"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return fmt.Errorf("%s: the command's result cannot be read: %w", op, err)
	}
	if status.Status == "Success" {
		return nil
	}
	for _, cause := range status.Details.Causes {
		if code, err := strconv.Atoi(cause.Message); err == nil && cause.Reason == "ExitCode" {
			return &ExitError{Code: code}
		}
	}
	return errors.New(Sentence(op, status.Reason, status.Message))
}
