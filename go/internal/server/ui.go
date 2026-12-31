package server

import (
	"bytes"
	"context"
	"embed"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/autostart"
	"github.com/aodianyun/flashcli/go/internal/diskfree"
	"github.com/aodianyun/flashcli/go/internal/gpu"
	"github.com/aodianyun/flashcli/go/internal/hostinfo"
	"github.com/aodianyun/flashcli/go/internal/modelrun"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/preflight"
	"github.com/aodianyun/flashcli/go/internal/version"
)

//go:embed web
var webFS embed.FS

//go:embed console
var consoleFS embed.FS

//go:embed openapi.yaml
var openapiDoc []byte

func (s *Server) apiDocs(w http.ResponseWriter, _ *http.Request) {
	blob := docsGeneratedBytes()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(blob)
}

func (s *Server) openapi(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(openAPIBytes())
}

// openAPIBytes returns the embedded contract with the running host version.
// The YAML keeps the contract itself; the daemon version is injected so
// /docs, Swagger UI, and CI clients never show a stale release number.
func openAPIBytes() []byte {
	blob := append([]byte(nil), openapiDoc...)
	needle := []byte("\n  version: ")
	if i := bytes.Index(blob, needle); i >= 0 {
		start := i + len(needle)
		if end := bytes.IndexByte(blob[start:], '\n'); end >= 0 {
			blob = append(append(append([]byte(nil), blob[:start]...), version.Version...), blob[start+end:]...)
		}
	}
	return blob
}

func (s *Server) system(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.systemSnapshot(r.Context()))
}

func (s *Server) systemSnapshot(ctx context.Context) map[string]any {
	out := map[string]any{
		"version":               version.Version,
		"protocol_version":      version.ProtocolVersion,
		"runtime_abi_version":   version.RuntimeABIVersion,
		"exec_protocol_version": version.ExecProtocolVersion,
		"os":                    runtime.GOOS,
		"arch":                  runtime.GOARCH,
		"started_at":            s.Started.UTC().Format(time.RFC3339),
		"uptime_seconds":        int64(time.Since(s.Started).Seconds()),
		"wsl":                   hostinfo.IsWSL(),
		"auth":                  s.authEnabled(),
	}
	if host, err := os.Hostname(); err == nil {
		out["hostname"] = host
	}
	if kernel := hostinfo.KernelRelease(); kernel != "" {
		out["kernel"] = kernel
	}
	var devices []gpu.Device
	if s.GPU != nil {
		if probed, err := s.GPU(ctx); err == nil {
			devices = probed
			out["gpu"] = probed
		} else {
			out["gpu_error"] = err.Error()
		}
	}
	var info *preflight.GpuInfo
	if len(devices) == 0 || hasNvidiaDevice(devices) {
		info = s.gpuStaticInfo()
	}
	if info == nil && len(devices) > 0 {
		info = preflight.GPUInfoFromDevices(devices)
	}
	if info != nil {
		out["vendor"] = info.Vendor
		out["accel"] = info.Accel
		out["runtime_tag"] = info.RuntimeTag
		if len(info.Runtimes) > 0 {
			out["runtimes"] = info.Runtimes
		}
		switch strings.ToLower(strings.TrimSpace(info.Vendor)) {
		case "nvidia":
			out["sm"] = info.SM
			out["cuda_tag"] = "cu" + info.CudaTag
			if info.TorchIndex != "" {
				out["torch_index"] = info.TorchIndex
			}
		case "amd":
			out["gfx"] = info.Accel
			if info.RuntimeTag != "" {
				out["rocm_tag"] = "rocm" + info.RuntimeTag
			}
		case "intel":
			if info.TorchIndex != "" {
				out["torch_index"] = info.TorchIndex
			}
		}
		if info.Driver != "" {
			out["driver_version"] = info.Driver
		}
		if info.CUDARaw != "" {
			out["cuda_version"] = info.CUDARaw
		}
	}
	status, err := autostart.ReadStatus(autostart.SystemMarkerPath(paths.Home()))
	if err != nil {
		out["autostart"] = "unknown"
	} else if status != "" {
		out["autostart"] = status
	}
	out["cpu"] = s.cpuPayload()
	if usage, err := diskfree.Usage(paths.Home()); err == nil {
		usedPct := 0.0
		if usage.Total > 0 {
			usedPct = float64(usage.Used) / float64(usage.Total) * 100
		}
		out["disk"] = map[string]any{
			"path":        paths.Home(),
			"total_bytes": usage.Total,
			"used_bytes":  usage.Used,
			"free_bytes":  usage.Free,
			"used_pct":    round3(usedPct),
		}
	}
	if s.Manager != nil {
		loaded, maxLoaded := s.Manager.Slots()
		out["loaded_count"] = loaded
		out["max_loaded"] = maxLoaded
		out["loaded"] = s.loadedWithStats(ctx)
	}
	return out
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	n := 200
	if raw := r.URL.Query().Get("lines"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			n = v
		}
	}
	if n < 1 {
		n = 1
	}
	if n > 2000 {
		n = 2000
	}
	kind := r.URL.Query().Get("kind")
	since := strings.TrimSpace(r.URL.Query().Get("since"))
	switch kind {
	case "", "server":
		sinceUnix, _ := strconv.ParseInt(since, 10, 64)
		ringEmpty := logRingLen() == 0
		lines := serverLogLinesSince(n, sinceUnix)
		// The persisted ring is authoritative (it also receives API and job
		// lines). journald is only a fallback for an early/uninitialized ring.
		if ringEmpty {
			if journal, err := journalTail(n, since); err == nil && len(journal) > 0 {
				lines = journal
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"kind": "server", "lines": lines})
	case "model":
		modelID := strings.TrimSpace(r.URL.Query().Get("model"))
		if modelID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "model is required"})
			return
		}
		if s.LogDir == "" {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "serve log directory is not configured"})
			return
		}
		refStr := s.refForModelRequest(r, modelID)
		path := filepath.Join(s.LogDir, serveLogName(refStr))
		lines, err := tailFile(path, n)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "log not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"kind": "model", "model": modelID, "lines": lines})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "kind must be server or model"})
	}
}

func serveLogName(refStr string) string {
	return modelrun.LogName(refStr)
}

// refForModelRequest maps an external model id to its internal bundle ref for
// log lookup. It prefers the shared resolver (alias cache/catalog) and falls
// back to the cached model view so logs stay readable offline.
func (s *Server) refForModelRequest(r *http.Request, modelID string) string {
	if resolved, fail := s.resolveManagementModel(r.Context(), r, modelID); fail == nil {
		return resolved.Ref
	}
	if s.Source != nil {
		if models, err := s.Source.Models(r.Context()); err == nil {
			for _, m := range models {
				if modelview.PublicModelID(m) == modelID || m.Ref == modelID {
					return m.Ref
				}
			}
		}
	}
	return modelID
}

// journalTail reads the service log from journald. The in-memory ring buffer is
// only a fallback for non-systemd dev runs.
func journalTail(n int, since string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	args := []string{"-u", "flashserver", "--no-pager",
		"-n", strconv.Itoa(n), "-o", "short-iso"}
	if secs, err := strconv.ParseUint(strings.TrimSpace(since), 10, 64); err == nil {
		args = append(args, "--since=@"+strconv.FormatUint(secs, 10))
	}
	out, err := exec.CommandContext(ctx, "journalctl", args...).Output()
	if err != nil {
		return nil, err
	}
	text := strings.TrimRight(string(out), "\n")
	if text == "" || strings.HasPrefix(text, "-- No entries --") {
		return nil, nil
	}
	return strings.Split(text, "\n"), nil
}

func (s *Server) downloadLogs(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if kind == "model" {
		modelID := strings.TrimSpace(r.URL.Query().Get("model"))
		if modelID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "model is required"})
			return
		}
		if s.LogDir == "" {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "serve log directory is not configured"})
			return
		}
		name := serveLogName(s.refForModelRequest(r, modelID))
		path := filepath.Join(s.LogDir, name)
		if _, err := os.Stat(path); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "log not found"})
			return
		}
		w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"")
		http.ServeFile(w, r, path)
		return
	}

	if path := LogFilePath(); path != "" {
		if _, err := os.Stat(path); err == nil {
			w.Header().Set("Content-Disposition", "attachment; filename=\"flashserver.log\"")
			http.ServeFile(w, r, path)
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	blob, err := exec.CommandContext(ctx, "journalctl", "-u", "flashserver", "--no-pager", "-o", "short-iso").Output()
	if err != nil || len(blob) == 0 {
		blob = []byte(strings.Join(serverLogLines(2000), "\n") + "\n")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"flashserver.log\"")
	_, _ = w.Write(blob)
}

func tailFile(path string, n int) ([]string, error) {
	return modelrun.TailLines(path, n)
}

// ui serves the embedded local console.
func (s *Server) ui(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/" || r.URL.Path == "":
		blob, err := readWeb("index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		html := strings.ReplaceAll(string(blob), "__FLASHCLI_TOKEN__", s.Token)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write([]byte(html))
	case strings.HasPrefix(r.URL.Path, "/ui/"):
		name := strings.TrimPrefix(r.URL.Path, "/ui/")
		if name == "" || strings.Contains(name, "..") {
			http.NotFound(w, r)
			return
		}
		blob, err := readWeb(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		writeAsset(w, name, blob)
	default:
		http.NotFound(w, r)
	}
}

// console serves the embedded model console under /console/. Its pages use
// relative asset URLs, so the trailing slash matters; the mux redirects
// /console to /console/.
func (s *Server) console(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/console/")
	if name == "" {
		name = "index.html"
	}
	if strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	blob, err := readConsole(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	writeAsset(w, name, blob)
}

// writeAsset sends one UI asset. Types are explicit because the host MIME
// table (for example the Windows registry) may map .js to a type browsers
// reject for ES modules.
func writeAsset(w http.ResponseWriter, name string, blob []byte) {
	contentType := "application/octet-stream"
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		contentType = "text/html; charset=utf-8"
	case ".css":
		contentType = "text/css; charset=utf-8"
	case ".js":
		contentType = "application/javascript; charset=utf-8"
	case ".svg":
		contentType = "image/svg+xml"
	case ".png":
		contentType = "image/png"
	case ".webp":
		contentType = "image/webp"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(blob)
}

// isUIAsset reports whether path belongs to the embedded web pages, which stay
// unauthenticated and out of the request log.
func isUIAsset(path string) bool {
	return path == "/console" || strings.HasPrefix(path, "/console/") || strings.HasPrefix(path, "/ui/")
}

// readWeb serves UI assets from FLASHCLI_WEB_DIR when set (development /
// customization) and from the embedded copy otherwise.
func readWeb(name string) ([]byte, error) {
	return readAsset(webFS, "web", "", name)
}

// readConsole is readWeb for the /console/ page; its override lives in the
// console subdirectory of FLASHCLI_WEB_DIR.
func readConsole(name string) ([]byte, error) {
	return readAsset(consoleFS, "console", "console", name)
}

func readAsset(embedded embed.FS, root, overrideSub, name string) ([]byte, error) {
	if dir := strings.TrimSpace(os.Getenv("FLASHCLI_WEB_DIR")); dir != "" {
		if blob, err := os.ReadFile(filepath.Join(dir, overrideSub, name)); err == nil {
			return blob, nil
		}
	}
	return embedded.ReadFile(root + "/" + name)
}
