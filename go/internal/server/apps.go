package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/apps"
	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/paths"
	refpkg "github.com/aodianyun/flashcli/go/internal/ref"
)

// appService returns the shared application service (tests may override it).
// Apps reach inference through the OpenAI gateway; the daemon does not start or
// stop their models.
func (s *Server) appService() *apps.Service {
	if s.AppService != nil {
		return s.AppService()
	}
	svc := apps.New(paths.Home())
	if s.LogDir != "" {
		svc.LogDir = s.LogDir
	}
	svc.GatewayBaseURL = s.gatewayBaseURL()
	// App installs must use the same device-scoped alias cache as the gateway.
	svc.DeviceID = func(ctx context.Context) string { return s.deviceQueryID(ctx) }
	svc.Busy = func(ref string) bool { return s.modelBusyOrPreloading(ref) }
	// Model preparation from an app must go through the same shared preload
	// flow as the model page: one preload job/state, the same /api/v1/models
	// display, and the same unload/clean blocking.
	basePrepare := svc.Prepare
	svc.Prepare = func(ctx context.Context, modelID, refStr string) error {
		if !refpkg.IsFlashHub(refStr) {
			return basePrepare(ctx, modelID, refStr)
		}
		return s.prepareAppModel(ctx, svc, modelID, refStr)
	}
	return svc
}

// prepareAppModel runs one app-driven model preparation through the shared
// preload flow and waits for it. Progress goes to the app job output; the
// preload store/job makes the model page and management API show the exact same
// "preloading" state as a manual preload.
func (s *Server) prepareAppModel(ctx context.Context, svc *apps.Service, modelID, refStr string) error {
	ns, model, version, err := modelref.Split(strings.TrimSpace(modelID))
	name := ""
	if err == nil {
		name = ns + "/" + model
	}
	if version == "" {
		if _, _, resolvedVersion, refErr := modelref.Split(refStr); refErr == nil {
			version = resolvedVersion
		}
	}
	deviceID := ""
	if svc.DeviceID != nil {
		deviceID = svc.DeviceID(ctx)
	}
	deviceTag := modelref.DeviceTag(deviceID)
	ready, jobID, err := s.ensurePreloadProgress(ctx, modelID, refStr, name, version, deviceTag,
		svc.Busy != nil, false, func(ev host.PullEvent) {
			if svc.Out != nil {
				fmt.Fprintf(svc.Out, "  %-8s %s\n", ev.Phase, ev.Message)
			}
		})
	if err != nil {
		return err
	}
	if ready || jobID == "" {
		return nil
	}
	job, ok := s.Jobs.Get(jobID)
	if !ok {
		return nil
	}
	select {
	case <-job.done:
		if job.state() != "done" {
			if job.Error != "" {
				return errors.New(job.Error)
			}
			return context.Canceled
		}
		return nil
	case <-ctx.Done():
		// The app job was canceled: stop the shared preload job instead of
		// letting it write after the app operation is gone.
		s.cancelPreloadJob(refStr)
		return ctx.Err()
	}
}

// gatewayBaseURL is the OpenAI gateway URL handed to installed applications.
// PublicHost (when configured) is what other machines can reach.
func (s *Server) gatewayBaseURL() string {
	host := strings.TrimSpace(s.PublicHost)
	if host == "" {
		host = strings.TrimSpace(s.Addr)
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	}
	host = strings.TrimPrefix(strings.TrimPrefix(host, "http://"), "https://")
	host = strings.TrimRight(host, "/")
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	port := "8790"
	if _, p, err := net.SplitHostPort(strings.TrimSpace(s.Addr)); err == nil && p != "" {
		port = p
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port = h, p
	}
	return "http://" + net.JoinHostPort(host, port) + "/v1"
}

// appList serves GET /v1/apps: FlashHub applications with local state overlay.
func (s *Server) appList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	list, total, err := flashhub.NewClient().ListApps(r.Context(), q.Get("search"), q.Get("domain"), atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	svc := s.appService()
	installed, _ := svc.Installed()
	type item struct {
		flashhub.AppSummary
		Installed bool   `json:"installed"`
		State     string `json:"state,omitempty"`
	}
	out := make([]item, 0, len(list))
	for _, a := range list {
		it := item{AppSummary: a}
		key := flashhub.AppRef{Name: a.Name, Version: a.Version}.String()
		if st, ok := installed[key]; ok {
			it.Installed = true
			it.State = st.State
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": out, "total": total})
}

// appManifest serves GET /v1/apps/{name}: manifest plus local state.
func (s *Server) appManifest(w http.ResponseWriter, r *http.Request) {
	ref := flashhub.AppRef{Name: r.PathValue("name"), Version: r.URL.Query().Get("version")}
	svc := s.appService()
	_, raw, err := svc.Manifest(r.Context(), ref)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	var manifest map[string]any
	_ = json.Unmarshal(raw, &manifest)
	// FlashHub names are case-insensitive; report the manifest's canonical
	// spelling so list rows, job keys, and registry keys stay aligned.
	name := ref.Name
	if v, ok := manifest["name"].(string); ok && strings.TrimSpace(v) != "" {
		name = v
	}
	version := ref.Version
	if version == "" {
		if v, ok := manifest["version"].(string); ok {
			version = v
		}
	}
	resp := map[string]any{"manifest": manifest, "name": name, "version": version}
	canonical := ref
	canonical.Name = name
	canonical.Version = version
	if key, err := svc.ResolveKey(canonical); err == nil {
		if st, ok, _ := svc.Registry.Get(key); ok {
			resp["local"] = st.Public()
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// appPrepare serves POST /v1/apps/{name}/prepare as an async job
// (pulls every default bundle; never runs install scripts).
func (s *Server) appPrepare(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version string   `json:"version"`
		Bundles []string `json:"bundles"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ref := flashhub.AppRef{Name: r.PathValue("name"), Version: body.Version}
	if ref.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "name is required"})
		return
	}
	job := s.Jobs.Start(context.Background(), "app-prepare", ref.String(), func(ctx context.Context, emit func(string, string)) error {
		svc := s.appService()
		svc.Out = emitWriter{emit: emit}
		_, err := svc.Install(ctx, ref.String(), apps.InstallOptions{
			NoInstall:   true,
			PrepareOnly: true,
			Force:       true,
			Bundles:     body.Bundles,
		})
		return err
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "state": job.state()})
}

// appInstall serves POST /v1/apps/{name}/install as an async job that
// runs the platform install command (when the caller allows it) and prepares
// the default models. Inference remains gateway/scheduler-owned.
//
// A daemon has no terminal, so it never guesses: `install_command` must be
// "run" (the user confirmed the command in the UI) or "skip" (install without
// the script). Missing/invalid values are rejected instead of silently running
// or skipping the script.
func (s *Server) appInstall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version        string   `json:"version"`
		Bundles        []string `json:"bundles"`
		InstallCommand string   `json:"install_command"`
		ClientOS       string   `json:"client_os"`
		ClientArch     string   `json:"client_arch"`
		Force          bool     `json:"force"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ref := flashhub.AppRef{Name: r.PathValue("name"), Version: body.Version}
	if ref.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "name is required"})
		return
	}
	var opts apps.InstallOptions
	switch strings.ToLower(strings.TrimSpace(body.InstallCommand)) {
	case "run":
		opts.Yes = true
	case "skip":
		opts.Confirm = func(string) bool { return false }
	case "client":
		opts.ScriptHandled = true
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": `install_command is required: "run" executes the command on the daemon host, "skip" does not run it, "client" means the caller already ran it on its own platform`,
		})
		return
	}
	opts.OS = strings.TrimSpace(body.ClientOS)
	opts.Arch = strings.TrimSpace(body.ClientArch)
	opts.Force = body.Force
	opts.Bundles = body.Bundles

	job := s.Jobs.Start(context.Background(), "app-install", ref.String(), func(ctx context.Context, emit func(string, string)) error {
		svc := s.appService()
		svc.Out = emitWriter{emit: emit}
		_, err := svc.Install(ctx, ref.String(), opts)
		return err
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "state": job.state()})
}

// appSetup serves POST /api/v1/apps/{name}/setup. It records the gateway
// connection and runs setup scripts; it never starts models.
func (s *Server) appSetup(w http.ResponseWriter, r *http.Request) {
	s.appLifecycle(w, r, "setup")
}

// appLifecycle runs setup for an application. The default response is the
// resulting AppState; `?async=1` returns a job whose events carry progress.
func (s *Server) appLifecycle(w http.ResponseWriter, r *http.Request, action string) {
	svc := s.appService()
	key, err := s.resolveAppKey(r, svc)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	var body struct {
		SetupScripts []string `json:"setup_scripts"`
		ClientHome   string   `json:"client_home"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	setup := apps.SetupOptions{
		Scripts:    body.SetupScripts,
		ClientHome: strings.TrimSpace(body.ClientHome),
		Provided:   body.SetupScripts != nil,
	}
	if r.URL.Query().Get("async") == "1" {
		job := s.Jobs.Start(context.Background(), "app-"+action, key, func(ctx context.Context, emit func(string, string)) error {
			svc := s.appService()
			svc.Out = emitWriter{emit: emit}
			return runAppLifecycle(ctx, svc, action, key, setup)
		})
		writeJSON(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "state": job.state()})
		return
	}
	serverLogf("app %s %s [begin]", action, key)
	svc.Out = io.Discard
	st, err := runAppLifecycleState(r.Context(), svc, action, key, setup)
	if err != nil {
		serverLogf("app %s %s [failed] %v", action, key, err)
		writeError(w, http.StatusConflict, err)
		return
	}
	serverLogf("app %s %s [done]", action, key)
	writeJSON(w, http.StatusOK, st.Public())
}

func runAppLifecycle(ctx context.Context, svc *apps.Service, action, key string, setup apps.SetupOptions) error {
	_, err := runAppLifecycleState(ctx, svc, action, key, setup)
	return err
}

func runAppLifecycleState(ctx context.Context, svc *apps.Service, action, key string, setup apps.SetupOptions) (apps.AppState, error) {
	return svc.SetupWithSetup(ctx, key, setup)
}

// appStatus serves GET /v1/apps/{name}/status.
func (s *Server) appStatus(w http.ResponseWriter, r *http.Request) {
	svc := s.appService()
	key, err := s.resolveAppKey(r, svc)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	st, err := svc.Status(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, st.Public())
}

// appUninstall serves DELETE /v1/apps/{name}.
func (s *Server) appUninstall(w http.ResponseWriter, r *http.Request) {
	svc := s.appService()
	key, err := s.resolveAppKey(r, svc)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	purge := r.URL.Query().Get("purge_models") == "1"
	serverLogf("app uninstall %s (purge_models=%t)", key, purge)
	st, err := svc.Uninstall(r.Context(), key, purge)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if purge {
		// The app service removes the model caches directly; drop the
		// corresponding preload intents so the model list cannot keep a
		// phantom row for assets that are gone.
		store := s.preloads()
		for _, mdl := range st.Models {
			store.remove(mdl.Ref)
		}
		s.invalidateWSSnapshots()
	}
	serverLogf("app uninstalled %s", key)
	writeJSON(w, http.StatusOK, map[string]any{"app": key, "state": "uninstalled", "models": len(st.Models)})
}

// appInstalled serves GET /v1/apps/installed.
func (s *Server) appInstalled(w http.ResponseWriter, r *http.Request) {
	installed, err := s.appService().Installed()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": apps.PublicInstalled(installed)})
}

func (s *Server) resolveAppKey(r *http.Request, svc *apps.Service) (string, error) {
	ref := flashhub.AppRef{Name: r.PathValue("name"), Version: r.URL.Query().Get("version")}
	return svc.ResolveKey(ref)
}

// emitWriter turns service output lines into job progress events.
type emitWriter struct {
	emit func(phase, message string)
}

func (w emitWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(string(p), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			w.emit("app", line)
		}
	}
	return len(p), nil
}

var _ io.Writer = emitWriter{}

func atoiDefault(s string, def int) int {
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n); err != nil || n <= 0 {
		return def
	}
	return n
}
