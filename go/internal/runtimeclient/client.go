// Package runtimeclient is the host-side client for flashserver-agent.
//
// It intentionally speaks only the stable JSON API; callers never invoke
// systemctl, WSL, or flashserver-setup directly.
package runtimeclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// Endpoint is the loopback control endpoint written by flashserver-agent.
type Endpoint struct {
	Schema    int       `json:"schema"`
	URL       string    `json:"control_url"`
	Token     string    `json:"token"`
	PID       int       `json:"pid"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
}

// Status mirrors the Agent status payload.
type Status struct {
	Schema           int       `json:"schema"`
	State            string    `json:"state"`
	Version          string    `json:"version"`
	RuntimeVersion   string    `json:"runtime_version"`
	MinCompatible    string    `json:"min_compatible"`
	Compatible       bool      `json:"compatible"`
	APIURL           string    `json:"api_url"`
	Service          string    `json:"service"`
	ServiceInstalled bool      `json:"service_installed"`
	ServiceActive    bool      `json:"service_active"`
	Health           bool      `json:"health"`
	RebootRequired   bool      `json:"reboot_required"`
	Error            string    `json:"error"`
	Progress         *Progress `json:"progress,omitempty"`
	Seq              uint64    `json:"seq"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Progress mirrors the Agent progress payload.
type Progress struct {
	Schema    int       `json:"schema"`
	Phase     string    `json:"phase"`
	Percent   int       `json:"percent"`
	Message   string    `json:"message,omitempty"`
	Version   string    `json:"version,omitempty"`
	Seq       uint64    `json:"seq"`
	UpdatedAt time.Time `json:"updated_at"`
}

// UpgradeRequest is sent to POST /v1/runtime/upgrade.
type UpgradeRequest struct {
	Version        string `json:"version"`
	AllowDowngrade bool   `json:"allow_downgrade"`
}

// Event is one SSE event from GET /v1/runtime/events.
type Event struct {
	Type     string    `json:"type"`
	Status   *Status   `json:"status,omitempty"`
	Progress *Progress `json:"progress,omitempty"`
}

// Client talks to a running flashserver-agent.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// Discover reads the Agent endpoint file.
func Discover(path string) (*Client, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var ep Endpoint
	if err := json.Unmarshal(data, &ep); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if ep.URL == "" || ep.Token == "" {
		return nil, fmt.Errorf("%s is missing control_url or token", path)
	}
	return &Client{BaseURL: strings.TrimRight(ep.URL, "/"), Token: ep.Token}, nil
}

// requestTimeout bounds ordinary request/response calls. Tests shorten it to
// prove long-lived streams do not use this client.
var requestTimeout = 60 * time.Second

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: requestTimeout}
}

// streamClient is used for the long-lived SSE endpoint. A total timeout would
// abort the stream after 60s; the transport still guards connection and
// response-header stalls, and the caller's context ends the stream.
func (c *Client) streamClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}}
}

func (c *Client) do(ctx context.Context, method, path string, out any) error {
	return c.doJSON(ctx, method, path, nil, out)
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload, out any) error {
	var reader io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, reader)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("X-Flashcli-Token", c.Token)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(bytes.NewReader(respBody)).Decode(out); err != nil {
		return fmt.Errorf("%s %s: decode: %w", method, path, err)
	}
	return nil
}

// Status returns the current runtime state.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var st Status
	err := c.do(ctx, http.MethodGet, "/v1/runtime/status", &st)
	return st, err
}

// Ensure starts an installed runtime if needed. It does not install.
func (c *Client) Ensure(ctx context.Context) (Status, error) {
	var st Status
	err := c.do(ctx, http.MethodPost, "/v1/runtime/ensure", &st)
	return st, err
}

// Start starts an installed runtime.
func (c *Client) Start(ctx context.Context) (Status, error) {
	var st Status
	err := c.do(ctx, http.MethodPost, "/v1/runtime/start", &st)
	return st, err
}

// Stop stops the runtime.
func (c *Client) Stop(ctx context.Context) (Status, error) {
	var st Status
	err := c.do(ctx, http.MethodPost, "/v1/runtime/stop", &st)
	return st, err
}

// Restart restarts the runtime.
func (c *Client) Restart(ctx context.Context) (Status, error) {
	var st Status
	err := c.do(ctx, http.MethodPost, "/v1/runtime/restart", &st)
	return st, err
}

// Upgrade installs the requested runtime release. An empty Version means the
// latest release. It fails with DOWNGRADE_BLOCKED unless AllowDowngrade is set.
func (c *Client) Upgrade(ctx context.Context, req UpgradeRequest) (Status, error) {
	var st Status
	if err := c.doJSON(ctx, http.MethodPost, "/v1/runtime/upgrade", req, &st); err != nil {
		return st, err
	}
	return st, nil
}

// Events streams status/progress/heartbeat events until ctx is cancelled or
// the connection closes. Returning an error from handle stops the stream.
func (c *Client) Events(ctx context.Context, handle func(Event) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+"/v1/runtime/events", nil)
	if err != nil {
		return err
	}
	if c.Token != "" {
		req.Header.Set("X-Flashcli-Token", c.Token)
	}
	resp, err := c.streamClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("events: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var eventType string
	var data strings.Builder
	dispatch := func() error {
		if eventType == "" && data.Len() == 0 {
			return nil
		}
		var ev Event
		if data.Len() > 0 {
			if err := json.Unmarshal([]byte(data.String()), &ev); err != nil {
				return fmt.Errorf("decode event: %w", err)
			}
		}
		if ev.Type == "" {
			ev.Type = eventType
		}
		eventType = ""
		data.Reset()
		return handle(ev)
	}
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if err := dispatch(); err != nil {
				return err
			}
		case strings.HasPrefix(line, "event:"):
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return dispatch()
}

// Logs returns the last tail lines of the service log.
func (c *Client) Logs(ctx context.Context, tail int) (string, error) {
	if tail <= 0 {
		tail = 200
	}
	var body struct {
		Logs string `json:"logs"`
	}
	path := fmt.Sprintf("/v1/runtime/logs?tail=%d", tail)
	if err := c.do(ctx, http.MethodGet, path, &body); err != nil {
		return "", err
	}
	return body.Logs, nil
}
