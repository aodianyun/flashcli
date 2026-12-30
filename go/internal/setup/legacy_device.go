package setup

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/device"
)

// runningDaemonEndpoint reads the existing server config to address the old
// daemon for identity migration before setup stops it.
func runningDaemonEndpoint(configPath, fallbackAddr, fallbackToken string) (string, string) {
	addr := strings.TrimSpace(fallbackAddr)
	token := strings.TrimSpace(fallbackToken)
	if strings.TrimSpace(configPath) != "" {
		if data, err := os.ReadFile(configPath); err == nil {
			var cfg struct {
				Addr  string `json:"addr"`
				Token string `json:"token"`
			}
			if json.Unmarshal(data, &cfg) == nil {
				if v := strings.TrimSpace(cfg.Addr); v != "" {
					addr = v
				}
				if v := strings.TrimSpace(cfg.Token); v != "" {
					token = v
				}
			}
		}
	}
	if addr == "" {
		addr = "127.0.0.1:8790"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://127.0.0.1:8790", token
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]", "localhost":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port), token
}

// queryRunningDeviceID reads the exact id held by a running old daemon through
// its loopback diagnostics endpoint. Only an existing config identifies an
// installed daemon worth migrating; a fresh install (missing config) must not
// query an unrelated loopback service. Empty means no old daemon answered.
func queryRunningDeviceID(ctx context.Context, configPath, fallbackAddr, fallbackToken string) string {
	if _, err := os.Stat(configPath); err != nil {
		return ""
	}
	base, token := runningDaemonEndpoint(configPath, fallbackAddr, fallbackToken)
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/api/v1/device-info", nil)
	if err != nil {
		return ""
	}
	if token != "" {
		req.Header.Set("X-Flashcli-Token", token)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return ""
	}
	var body struct {
		DeviceID string `json:"device_id"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body) != nil {
		return ""
	}
	id := strings.TrimSpace(body.DeviceID)
	if !device.ValidID(id) {
		return ""
	}
	return id
}

// systemdUnitDeviceID extracts Environment=FLASHCLI_DEVICE_ID from a unit file.
func systemdUnitDeviceID(unit string) string {
	for _, raw := range strings.Split(strings.ReplaceAll(unit, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "Environment=") {
			continue
		}
		value := strings.TrimPrefix(line, "Environment=")
		idx := strings.Index(value, "FLASHCLI_DEVICE_ID=")
		if idx < 0 {
			continue
		}
		rest := strings.TrimSpace(value[idx+len("FLASHCLI_DEVICE_ID="):])
		rest = strings.TrimLeft(rest, `"`)
		if end := strings.IndexAny(rest, " \t\""); end >= 0 {
			rest = rest[:end]
		}
		rest = strings.Trim(rest, `"`)
		if device.ValidID(rest) {
			return rest
		}
	}
	return ""
}

// replaceSystemdUnitDeviceID rewrites the service unit's injected device id.
// It replaces an existing FLASHCLI_DEVICE_ID line, or inserts one after
// FLASHCLI_HOME (or after [Service]).
func replaceSystemdUnitDeviceID(unit, id string) string {
	unit = strings.ReplaceAll(unit, "\r\n", "\n")
	lines := strings.Split(unit, "\n")
	out := make([]string, 0, len(lines)+1)
	replaced := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Environment=") && strings.Contains(trimmed, "FLASHCLI_DEVICE_ID=") {
			if !replaced {
				out = append(out, "Environment=FLASHCLI_DEVICE_ID="+id)
				replaced = true
			}
			continue
		}
		out = append(out, line)
	}
	if !replaced {
		insert := -1
		serviceAt := -1
		for i, line := range out {
			trimmed := strings.TrimSpace(line)
			if serviceAt < 0 && trimmed == "[Service]" {
				serviceAt = i + 1
			}
			if strings.HasPrefix(trimmed, "Environment=FLASHCLI_HOME=") {
				insert = i + 1
				break
			}
		}
		if insert < 0 {
			insert = serviceAt
		}
		if insert < 0 {
			insert = len(out)
		}
		next := make([]string, 0, len(out)+1)
		next = append(next, out[:insert]...)
		next = append(next, "Environment=FLASHCLI_DEVICE_ID="+id)
		next = append(next, out[insert:]...)
		out = next
	}
	result := strings.Join(out, "\n")
	if !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result
}
