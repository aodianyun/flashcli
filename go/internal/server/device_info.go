package server

import (
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/version"
)

// deviceInfo serves GET /api/v1/device-info for the local desktop diagnostics
// dialog. It is the only API that returns device_id and the exact FlashHub
// device-report payload: the endpoint is loopback-only and read-only.
func (s *Server) deviceInfo(w http.ResponseWriter, r *http.Request) {
	if !loopbackRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error": "device info is only available on loopback",
		})
		return
	}
	ctx := r.Context()
	identity := s.ensureDeviceIdentity(ctx)
	hostname, _ := os.Hostname()
	kernel := ""
	if blob, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		kernel = strings.TrimSpace(string(blob))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":        identity.ID,
		"device_id_source": identity.Source,
		"device_kind":      identity.Kind,
		"gpu_model":        reportModel(identity),
		"hostname":         hostname,
		"os":               runtime.GOOS,
		"arch":             runtime.GOARCH,
		"kernel":           kernel,
		"wsl":              isWSL(),
		"version":          version.Version,
		"flashhub_report":  s.deviceReport(ctx, identity).Payload(),
	})
}

// loopbackRequest reports whether the TCP peer is on the loopback interface.
// Device identity is local diagnostics only; a LAN-bound daemon must not hand
// the opaque id to remote clients through this route.
func loopbackRequest(r *http.Request) bool {
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
