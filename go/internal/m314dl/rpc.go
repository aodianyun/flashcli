package m314dl

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Job is one RPC download job (GET /jobs/{id}).
type Job struct {
	ID       int64  `json:"id"`
	URL      string `json:"url"`
	State    string `json:"state"` // running | done | error
	Progress string `json:"progress"`
	Error    string `json:"error"`
	Log      string `json:"log"`
}

// Health is the GET /health response.
type Health struct {
	Status  string `json:"status"`
	Running int    `json:"running"`
	Total   int    `json:"total"`
	Max     int    `json:"max"`
}

// Client drives one m314dl RPC server (`m314dl -rpc`). The server spawns a
// child process per job, so a client is short-lived: start it for a download,
// submit one job, then close.
type Client struct {
	base   string
	secret string
	http   *http.Client
	cmd    *exec.Cmd
	done   chan struct{}
	tail   *tailBuffer
}

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

const tailLimit = 8 << 10

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > tailLimit {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-tailLimit/2:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// Start launches `m314dl -rpc` on a loopback port and waits until /health is up.
func Start(ctx context.Context, bin string) (*Client, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, err
	}
	c := &Client{
		base:   "http://" + addr,
		secret: hex.EncodeToString(tokenBytes),
		http:   &http.Client{Timeout: 15 * time.Second},
		done:   make(chan struct{}),
		tail:   &tailBuffer{},
	}
	c.cmd = exec.Command(bin,
		"-rpc", addr,
		"-rpc-secret", c.secret,
		"-rpc-max-jobs", "1",
		"-rpc-retain", "5m",
	)
	hardenServer(c.cmd)
	c.cmd.Stdout = c.tail
	c.cmd.Stderr = c.tail
	if err := c.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		_ = c.cmd.Wait()
		close(c.done)
	}()

	deadline := time.Now().Add(15 * time.Second)
	for {
		select {
		case <-ctx.Done():
			c.Close()
			return nil, ctx.Err()
		case <-c.done:
			msg := c.tail.String()
			if msg == "" {
				msg = "process exited"
			}
			return nil, fmt.Errorf("m314dl RPC exited during startup: %s", msg)
		default:
		}
		if err := c.Health(ctx); err == nil {
			return c, nil
		}
		if time.Now().After(deadline) {
			c.Close()
			return nil, fmt.Errorf("m314dl RPC did not start on %s: %s", addr, c.tail.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Close stops the RPC server (and its running jobs).
func (c *Client) Close() {
	if c == nil || c.cmd == nil || c.cmd.Process == nil {
		return
	}
	if err := c.cmd.Process.Signal(os.Interrupt); err != nil {
		// Windows cannot deliver SIGINT; kill instead of waiting for a signal
		// the process will never see.
		_ = c.cmd.Process.Kill()
	}
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.done
	}
	c.cmd = nil
}

func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		blob, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(blob)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	blob, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(blob)))
	}
	return blob, nil
}

// Health checks the RPC server.
func (c *Client) Health(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodGet, "/health", nil)
	return err
}

// Add submits a download job and returns its id.
func (c *Client) Add(ctx context.Context, url string, args []string) (int64, error) {
	blob, err := c.do(ctx, http.MethodPost, "/add", map[string]any{"url": url, "args": args})
	if err != nil {
		return 0, err
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(blob, &out); err != nil {
		return 0, fmt.Errorf("m314dl /add response: %w", err)
	}
	if out.ID == 0 {
		return 0, fmt.Errorf("m314dl /add returned no job id: %s", strings.TrimSpace(string(blob)))
	}
	return out.ID, nil
}

// Jobs lists all jobs (no log payload).
func (c *Client) Jobs(ctx context.Context) ([]Job, error) {
	blob, err := c.do(ctx, http.MethodGet, "/jobs", nil)
	if err != nil {
		return nil, err
	}
	var out []Job
	if err := json.Unmarshal(blob, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Job fetches one job, including its captured log.
func (c *Client) Job(ctx context.Context, id int64) (Job, error) {
	blob, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/jobs/%d", id), nil)
	if err != nil {
		return Job{}, err
	}
	var out Job
	if err := json.Unmarshal(blob, &out); err != nil {
		return Job{}, err
	}
	return out, nil
}

// Stop asks a job to stop gracefully (SIGINT; resume state stays).
func (c *Client) Stop(ctx context.Context, id int64) error {
	_, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/jobs/%d/stop", id), nil)
	return err
}
