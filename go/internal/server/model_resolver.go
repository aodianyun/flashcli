package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/ref"
)

const modelAliasTTL = 30 * time.Minute

type modelCacheEntry struct {
	Requested  string    `json:"requested"`
	Ref        string    `json:"ref"`
	Owner      string    `json:"owner,omitempty"`
	Name       string    `json:"name,omitempty"`
	Version    string    `json:"version,omitempty"`
	Repo       string    `json:"repo,omitempty"`
	ResolvedAt time.Time `json:"resolved_at"`
}

type modelCacheFile struct {
	Version   int                        `json:"version"`
	DeviceTag string                     `json:"device_tag,omitempty"`
	Models    map[string]modelCacheEntry `json:"models"`
}

// ResolvedModel separates the client-facing model id from the internal bundle
// ref used by cache, scheduler, and leases.
type ResolvedModel struct {
	Requested string
	Ref       string
	Owner     string
	Name      string
	Version   string
	Repo      string
	Source    string // bundle-ref | flashhub | cache
}

type modelResolveError struct {
	status  int
	code    string
	typ     string
	message string
	ref     string
	retry   int
}

func (e *modelResolveError) gatewayFailure() *gatewayFailure {
	return &gatewayFailure{Status: e.status, Code: e.code, Type: e.typ, Message: e.message, Ref: e.ref, Retry: e.retry}
}

func (e *modelResolveError) Error() string { return e.message }

func modelCachePath() string {
	return filepath.Join(paths.Home(), "flashserver", "model-aliases.json")
}

func (s *Server) loadModelCacheLocked(deviceID string) {
	if s.modelCacheLoaded && s.modelCacheDeviceID == deviceID {
		return
	}
	s.modelCacheLoaded = true
	s.modelCacheDeviceID = deviceID
	s.modelCache = map[string]modelCacheEntry{}
	blob, err := os.ReadFile(modelCachePath())
	if err != nil {
		return
	}
	var file modelCacheFile
	if json.Unmarshal(blob, &file) != nil || file.Models == nil {
		return
	}
	if deviceID != "" && file.DeviceTag != "" && file.DeviceTag != deviceCacheTag(deviceID) {
		return
	}
	s.modelCache = file.Models
}

func (s *Server) saveModelCacheLocked() {
	blob, err := json.MarshalIndent(modelCacheFile{
		Version: 1, DeviceTag: deviceCacheTag(s.modelCacheDeviceID), Models: s.modelCache,
	}, "", "  ")
	if err != nil {
		return
	}
	path := modelCachePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(blob, '\n'), 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func aliasKey(requested, repo, version string) string {
	return strings.TrimSpace(requested) + "\x00" + strings.TrimSpace(repo) + "\x00" + strings.TrimSpace(version)
}

// deviceCacheTag lets the alias cache invalidate on a device change without
// persisting the device id itself.
func deviceCacheTag(deviceID string) string {
	if deviceID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(deviceID))
	return hex.EncodeToString(sum[:8])
}

func (s *Server) resolveModel(ctx context.Context, requested, repo, version string) (ResolvedModel, *gatewayFailure) {
	return s.resolveModelWith(ctx, requested, repo, version, false)
}

// resolveModelWith is resolveModel with an alias-cache bypass. A fresh
// resolution always asks FlashHub, so an explicit "re-fetch the bundle ref"
// sees the model's current default version instead of a cached alias.
func (s *Server) resolveModelWith(ctx context.Context, requested, repo, version string, fresh bool) (ResolvedModel, *gatewayFailure) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return ResolvedModel{}, &gatewayFailure{Status: http.StatusBadRequest, Code: "model_required", Type: "invalid_request_error", Message: "model is required"}
	}
	if ref.IsFlashHub(requested) {
		return ResolvedModel{Requested: requested, Ref: requested, Source: "bundle-ref"}, nil
	}
	parts := strings.Split(requested, "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return ResolvedModel{}, &gatewayFailure{Status: http.StatusBadRequest, Code: "invalid_model", Type: "invalid_request_error",
			Message: "model must be a full bundle ref or namespace/model", Ref: requested}
	}
	if s.Catalog == nil {
		return ResolvedModel{}, &gatewayFailure{Status: http.StatusServiceUnavailable, Code: "catalog_unavailable", Type: "server_error",
			Message: "FlashHub catalog is not configured", Ref: requested, Retry: 5}
	}

	deviceID := s.deviceQueryID(ctx)
	key := aliasKey(requested, repo, version)
	s.modelCacheMu.Lock()
	s.loadModelCacheLocked(deviceID)
	cached, hasCache := s.modelCache[key]
	s.modelCacheMu.Unlock()

	if !fresh && hasCache && time.Since(cached.ResolvedAt) < modelAliasTTL {
		return ResolvedModel{Requested: requested, Ref: cached.Ref, Owner: cached.Owner, Name: cached.Name,
			Version: cached.Version, Repo: cached.Repo, Source: "cache"}, nil
	}

	model, err := s.Catalog.GetModel(ctx, parts[0], parts[1], version, repo)
	if err != nil {
		if !fresh && hasCache && !strings.Contains(err.Error(), "HTTP 404") {
			return ResolvedModel{Requested: requested, Ref: cached.Ref, Owner: cached.Owner, Name: cached.Name,
				Version: cached.Version, Repo: cached.Repo, Source: "cache"}, nil
		}
		status := http.StatusServiceUnavailable
		code := "catalog_unavailable"
		if strings.Contains(err.Error(), "HTTP 404") {
			status = http.StatusNotFound
			code = "model_not_found"
		}
		return ResolvedModel{}, &gatewayFailure{Status: status, Code: code, Type: "invalid_request_error",
			Message: err.Error(), Ref: requested, Retry: 5}
	}

	owner := strings.TrimSpace(model.Organization.Name)
	name := strings.TrimSpace(model.Name)
	ver := strings.TrimSpace(model.Version)
	if owner == "" || name == "" || ver == "" {
		return ResolvedModel{}, &gatewayFailure{Status: http.StatusUnprocessableEntity, Code: "model_not_resolvable",
			Type: "invalid_request_error", Message: "model does not resolve to a public bundle version", Ref: requested}
	}
	resolvedRef := owner + "/" + name + ":" + ver
	if !ref.IsFlashHub(resolvedRef) {
		return ResolvedModel{}, &gatewayFailure{Status: http.StatusUnprocessableEntity, Code: "model_not_resolvable",
			Type: "invalid_request_error", Message: "resolved model is not a FlashHub bundle ref: " + resolvedRef, Ref: requested}
	}
	out := ResolvedModel{Requested: requested, Ref: resolvedRef, Owner: owner, Name: name, Version: ver,
		Repo: owner + "/" + name, Source: "flashhub"}
	s.modelCacheMu.Lock()
	s.loadModelCacheLocked(deviceID)
	s.modelCache[key] = modelCacheEntry{Requested: requested, Ref: out.Ref, Owner: owner, Name: name,
		Version: ver, Repo: out.Repo, ResolvedAt: time.Now().UTC()}
	s.saveModelCacheLocked()
	s.modelCacheMu.Unlock()
	return out, nil
}

func (s *Server) resolveRequestModel(ctx context.Context, r *http.Request, requested string) (ResolvedModel, *gatewayFailure) {
	return s.resolveModel(ctx, requested, r.Header.Get("X-Flashcli-Repo"), r.Header.Get("X-Flashcli-Version"))
}

// resolveManagementModel keeps the historical short model:version form used by
// the management API and tests, while the public gateway stays strict.
func (s *Server) resolveManagementModel(ctx context.Context, r *http.Request, requested string) (ResolvedModel, *gatewayFailure) {
	return s.resolveManagementModelRequest(ctx, r, requested, "", false)
}

// resolveManagementModelRequest accepts an explicit bundle repo and can bypass
// the alias cache. A pinned ref still wins, so only namespace/model values are
// re-resolved against FlashHub.
func (s *Server) resolveManagementModelRequest(ctx context.Context, r *http.Request, requested, repo string, fresh bool) (ResolvedModel, *gatewayFailure) {
	requested = strings.TrimSpace(requested)
	if strings.Contains(requested, ":") && !strings.Contains(requested, "/") {
		return ResolvedModel{Requested: requested, Ref: requested, Source: "bundle-ref"}, nil
	}
	if filepath.IsAbs(requested) || strings.HasPrefix(requested, "~") || strings.HasPrefix(requested, ".") {
		return ResolvedModel{Requested: requested, Ref: requested, Source: "local-bundle"}, nil
	}
	repo = strings.TrimSpace(repo)
	if repo == "" {
		repo = r.Header.Get("X-Flashcli-Repo")
	}
	return s.resolveModelWith(ctx, requested, repo, r.Header.Get("X-Flashcli-Version"), fresh)
}

// selectGatewayModel applies the body/query conflict rules before resolution.
func selectGatewayModel(bodyRef, queryRef string) (string, *gatewayFailure) {
	bodyRef = strings.TrimSpace(bodyRef)
	queryRef = strings.TrimSpace(queryRef)
	if bodyRef != "" && queryRef != "" && bodyRef != queryRef {
		return "", &gatewayFailure{Status: http.StatusBadRequest, Code: "model_conflict", Type: "invalid_request_error",
			Message: "model in the request body and the model query parameter must match", Ref: bodyRef}
	}
	if bodyRef != "" {
		return bodyRef, nil
	}
	if queryRef != "" {
		return queryRef, nil
	}
	return "", &gatewayFailure{Status: http.StatusBadRequest, Code: "model_required", Type: "invalid_request_error", Message: "model is required"}
}

func hasManifestFile(files []flashhub.FileInfo) bool {
	for _, file := range files {
		path := strings.Trim(strings.TrimSpace(file.FilePath), "/")
		if path == flashhub.ManifestPath || strings.HasSuffix(path, "/"+flashhub.ManifestPath) {
			return true
		}
	}
	return false
}
