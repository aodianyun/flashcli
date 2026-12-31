package server

import (
	"context"
	"errors"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/ref"
)

type modelCacheEntry = modelref.CacheEntry
type modelCacheFile = modelref.CacheFile

// ResolvedModel separates the client-facing model id from the internal bundle
// ref used by cache, scheduler, and leases.
type ResolvedModel struct {
	Requested string
	ModelName string
	Ref       string
	Owner     string
	Name      string
	Version   string
	Repo      string
	Source    string // flashhub | cache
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
	return modelref.DefaultCachePath()
}

// modelIdentityForRequest derives the normalized model name/version from a
// request id and the resolved ref. The request supplies the model name; the ref
// supplies the resolved version when the request was versionless.
func modelIdentityForRequest(requested, refStr string) (name, version string) {
	ns, model, ver, err := modelref.Split(strings.TrimSpace(requested))
	if err == nil && ns != "" && model != "" {
		name = ns + "/" + model
		version = ver
	}
	if version == "" {
		_, _, v, refErr := modelref.Split(strings.TrimSpace(refStr))
		if refErr == nil {
			version = v
		}
	}
	return name, version
}

func (s *Server) aliasCache(deviceID string) *modelref.Cache {
	s.modelCacheMu.Lock()
	defer s.modelCacheMu.Unlock()
	if s.modelCache == nil || s.modelCacheDeviceID != deviceID {
		s.modelCache = modelref.OpenCache(modelCachePath(), deviceID)
		s.modelCacheDeviceID = deviceID
	}
	return s.modelCache
}

// forgetAliases drops cached resolutions that point at refs that were just
// deleted. Without this a later prepare would resolve the versionless model id
// through the dangling alias and recreate the removed ref instead of asking
// FlashHub for the current publish.
func (s *Server) forgetAliases(ctx context.Context, refs ...string) {
	if len(refs) == 0 {
		return
	}
	if _, err := os.Stat(modelCachePath()); err != nil {
		return
	}
	if n := s.aliasCache(s.deviceQueryID(ctx)).ForgetRefs(refs...); n > 0 {
		serverLogf("model aliases: dropped %d entries for removed refs", n)
	}
}

func (s *Server) resolveModel(ctx context.Context, requested, repo, version string) (ResolvedModel, *gatewayFailure) {
	return s.resolveModelWith(ctx, requested, repo, version, false)
}

// localModelIDForRequest pins the cached marker lookup to the requested id,
// honoring an explicit version override when the request id is versionless.
func localModelIDForRequest(requested, version string) string {
	ns, name, refVersion, err := modelref.Split(requested)
	if err != nil {
		return requested
	}
	pin := strings.TrimSpace(version)
	if pin == "" {
		pin = refVersion
	}
	if pin == "" {
		return ns + "/" + name
	}
	return ns + "/" + name + ":" + pin
}

func resolvedModelFromLocal(requested string, local modelview.Model) ResolvedModel {
	owner, name, _, _ := modelref.Split(local.Ref)
	repo := ""
	if owner != "" && name != "" {
		repo = owner + "/" + name
	}
	return ResolvedModel{
		Requested: requested,
		ModelName: local.ModelName,
		Ref:       local.Ref,
		Owner:     owner,
		Name:      name,
		Version:   local.ModelVersion,
		Repo:      repo,
		Source:    "cache",
	}
}

// resolveModelWith is resolveModel with an alias-cache bypass. Aliases persist
// until an explicit fresh resolution (the desktop resync option), a device
// change, or removal of the alias file; a fresh resolution always asks
// FlashHub so it sees the model's current default version. Non-fresh
// resolution is local-first: the current device's cached markers satisfy a
// request before the catalog is queried. Only FlashHub model ids are accepted;
// bundle refs are internal and have no pass-through.
func (s *Server) resolveModelWith(ctx context.Context, requested, repo, version string, fresh bool) (ResolvedModel, *gatewayFailure) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return ResolvedModel{}, &gatewayFailure{Status: http.StatusBadRequest, Code: "model_required", Type: "invalid_request_error", Message: "model is required"}
	}

	// A resolved model id can have the same namespace/name:version shape as a
	// bundle ref (google/gemma-4-E2B-it:1.0.1). The alias cache is the only
	// authoritative way to tell them apart on this device, so consult it
	// before treating the value as a bundle ref. Otherwise the gateway asks
	// FlashHub for a repository that does not exist and reports a 404 instead
	// of routing to the installed bundle.
	deviceID := s.deviceQueryID(ctx)
	deviceTag := modelref.DeviceTag(deviceID)
	cache := s.aliasCache(deviceID)
	cached, hasCache := cache.Get(requested, version)
	if !fresh && hasCache {
		return ResolvedModel{Requested: requested, ModelName: cached.ModelName, Ref: cached.Ref, Owner: cached.Owner, Name: cached.Name,
			Version: cached.Version, Repo: cached.Repo, Source: "cache"}, nil
	}
	// Only FlashHub model ids are accepted from external requests. Bundle refs
	// are internal cache/routing keys and have no pass-through.
	if _, _, _, err := modelref.Split(requested); err != nil {
		return ResolvedModel{}, &gatewayFailure{Status: http.StatusBadRequest, Code: "invalid_model", Type: "invalid_request_error",
			Message: "model must be a FlashHub namespace/model id", Ref: requested}
	}
	// Local-first: a cached bundle marker for the current device satisfies the
	// request even when the alias cache was invalidated or missing and the
	// FlashHub catalog is unreachable/unbound. Only a real cache miss (or an
	// explicit resync with fresh=true) asks FlashHub.
	if !fresh {
		if local, ok := modelview.LocalModel(localModelIDForRequest(requested, version), deviceTag); ok {
			return resolvedModelFromLocal(requested, local), nil
		}
	}
	if s.Catalog == nil {
		s.recordDiagnostic(DiagnosticEvent{
			Level: "error", Kind: "catalog", Event: "catalog_unavailable",
			RequestID: schedulerRequestID(ctx), Model: requested,
			Message: "FlashHub catalog is not configured",
			Details: map[string]any{"operation": "resolve_model"},
		})
		return ResolvedModel{}, &gatewayFailure{Status: http.StatusServiceUnavailable, Code: "catalog_unavailable", Type: "server_error",
			Message: "FlashHub catalog is not configured", Ref: requested, Retry: 5}
	}

	resolved, err := modelref.Resolve(ctx, s.Catalog, requested, repo, version, deviceID)
	if err != nil {
		if !fresh && hasCache && !strings.Contains(err.Error(), "HTTP 404") {
			return ResolvedModel{Requested: requested, ModelName: cached.ModelName, Ref: cached.Ref, Owner: cached.Owner, Name: cached.Name,
				Version: cached.Version, Repo: cached.Repo, Source: "cache"}, nil
		}
		var invalid *modelref.InvalidError
		var incomplete *modelref.IncompleteError
		var mismatch *modelref.VersionMismatchError
		switch {
		case errors.As(err, &invalid):
			return ResolvedModel{}, &gatewayFailure{Status: http.StatusBadRequest, Code: "invalid_model",
				Type: "invalid_request_error", Message: err.Error(), Ref: requested}
		case errors.As(err, &incomplete), errors.As(err, &mismatch):
			return ResolvedModel{}, &gatewayFailure{Status: http.StatusUnprocessableEntity, Code: "model_not_resolvable",
				Type: "invalid_request_error", Message: err.Error(), Ref: requested}
		}
		// Local-first management: a catalog outage must not block unload, clean,
		// options, or log access for a model whose cache is present. The marker
		// set already records the model id, so use it without inventing a ref.
		if !fresh && !strings.Contains(err.Error(), "HTTP 404") {
			if ref := modelview.PreferredModelRef(requested); ref != "" {
				name, version := modelIdentityForRequest(requested, ref)
				return ResolvedModel{Requested: requested, ModelName: name, Ref: ref, Version: version, Source: "cache"}, nil
			}
		}
		status := http.StatusServiceUnavailable
		code := "catalog_unavailable"
		event := "catalog_unavailable"
		if strings.Contains(err.Error(), "HTTP 404") {
			status = http.StatusNotFound
			code = "model_not_found"
			event = "model_not_found"
		} else if catalogTimeout(err) {
			event = "catalog_timeout"
		}
		s.recordDiagnostic(DiagnosticEvent{
			Level: "error", Kind: "catalog", Event: event,
			RequestID: schedulerRequestID(ctx), Model: requested,
			Message: err.Error(),
			Details: map[string]any{"operation": "resolve_model", "http_status": status, "code": code},
		})
		return ResolvedModel{}, &gatewayFailure{Status: status, Code: code, Type: "invalid_request_error",
			Message: err.Error(), Ref: requested, Retry: 5}
	}
	if !ref.IsFlashHub(resolved.Ref) {
		return ResolvedModel{}, &gatewayFailure{Status: http.StatusUnprocessableEntity, Code: "model_not_resolvable",
			Type: "invalid_request_error", Message: "resolved model has no valid bundle identity", Ref: requested}
	}
	out := ResolvedModel{Requested: requested, ModelName: resolved.ModelName, Ref: resolved.Ref, Owner: resolved.Owner, Name: resolved.Name,
		Version: resolved.Version, Repo: resolved.Repo, Source: "flashhub"}
	cache.Put(requested, version, modelref.CacheEntry{
		Requested: requested, ModelName: out.ModelName, Ref: out.Ref, Owner: out.Owner, Name: out.Name,
		Version: out.Version, Repo: out.Repo, ResolvedAt: time.Now().UTC(),
	})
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

// localBundlePath reports values that are explicit local development inputs,
// not FlashHub model ids. They stay local and are never resolved through the
// catalog.
func localBundlePath(raw string) bool {
	s := strings.TrimSpace(raw)
	return filepath.IsAbs(s) || strings.HasPrefix(s, "~") || strings.HasPrefix(s, ".")
}

// resolveManagementModelRequest accepts an explicit bundle repo hint and can
// bypass the alias cache. External identifiers are FlashHub model ids only;
// local paths and legacy bundle/short refs are rejected everywhere.
func (s *Server) resolveManagementModelRequest(ctx context.Context, r *http.Request, requested, repo string, fresh bool) (ResolvedModel, *gatewayFailure) {
	requested = strings.TrimSpace(requested)
	// Local bundle paths are an explicit development/cache-management input,
	// not a bundle ref. They stay local and are never advertised as model ids.
	if localBundlePath(requested) {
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
