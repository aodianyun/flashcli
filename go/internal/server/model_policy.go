package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/modelview"
	"github.com/aodianyun/flashcli/go/internal/paths"
)

// Resident scheduling policies persisted per full model version.
const (
	policyOnDemand = "on_demand"
	policyResident = "resident"
)

type modelPolicyEntry struct {
	Model     string    `json:"model"`
	Ref       string    `json:"ref,omitempty"`
	Policy    string    `json:"policy"`
	UpdatedAt time.Time `json:"updated_at"`
}

type modelPolicyFile struct {
	Models map[string]modelPolicyEntry `json:"models"`
}

// modelPolicyStore persists the operator's warm/resident policy per model
// version. Process residency itself is not persisted: policies survive a
// daemon restart, resident processes do not (call warm again).
type modelPolicyStore struct {
	mu      sync.Mutex
	path    string
	entries map[string]modelPolicyEntry
	loaded  bool
}

func newModelPolicyStore(path string) *modelPolicyStore {
	return &modelPolicyStore{path: path, entries: map[string]modelPolicyEntry{}}
}

func (p *modelPolicyStore) ensureLoaded() {
	if p.loaded {
		return
	}
	p.loaded = true
	if p.path == "" {
		return
	}
	blob, err := os.ReadFile(p.path)
	if err != nil {
		return
	}
	var file modelPolicyFile
	if json.Unmarshal(blob, &file) != nil || file.Models == nil {
		return
	}
	p.entries = file.Models
}

func (p *modelPolicyStore) saveLocked() {
	if p.path == "" {
		return
	}
	blob, err := json.MarshalIndent(modelPolicyFile{Models: p.entries}, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o755); err != nil {
		return
	}
	tmp := p.path + ".tmp"
	if err := os.WriteFile(tmp, append(blob, '\n'), 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, p.path)
}

func (p *modelPolicyStore) entry(model string) (modelPolicyEntry, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureLoaded()
	e, ok := p.entries[model]
	return e, ok
}

func (p *modelPolicyStore) set(model, ref, policy string) (modelPolicyEntry, error) {
	if policy != policyOnDemand && policy != policyResident {
		return modelPolicyEntry{}, fmt.Errorf("policy must be %q or %q", policyOnDemand, policyResident)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureLoaded()
	e := modelPolicyEntry{Model: model, Ref: ref, Policy: policy, UpdatedAt: time.Now().UTC()}
	p.entries[model] = e
	p.saveLocked()
	return e, nil
}

func (p *modelPolicyStore) snapshot() []modelPolicyEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureLoaded()
	out := make([]modelPolicyEntry, 0, len(p.entries))
	for _, e := range p.entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

// isProtectedRef reports whether ref's model is pinned resident by policy. It
// matches both the stored ref and the external model id so a re-resolved ref
// for the same version stays protected.
func (p *modelPolicyStore) isProtectedRef(ref string) bool {
	if p == nil || strings.TrimSpace(ref) == "" {
		return false
	}
	modelIDs := []string{ref, modelIDForRef(ref)}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureLoaded()
	for _, e := range p.entries {
		if e.Policy != policyResident {
			continue
		}
		if e.Ref != "" && e.Ref == ref {
			return true
		}
		for _, id := range modelIDs {
			if id != "" && e.Model == id {
				return true
			}
		}
	}
	return false
}

// policies returns the process-wide policy store (lazy for test servers built
// without New/NewFromConfig).
func (s *Server) policies() *modelPolicyStore {
	s.policyMu.Lock()
	defer s.policyMu.Unlock()
	if s.Policies == nil {
		s.Policies = newModelPolicyStore(filepath.Join(paths.Home(), "flashserver", "model-policies.json"))
	}
	return s.Policies
}

// bindPolicyProtection installs the policy predicate on the scheduler. It is
// idempotent and called when the handler tree is built and after policy
// changes.
func (s *Server) bindPolicyProtection() {
	if s.Scheduler != nil {
		s.Scheduler.SetProtected(s.policies().isProtectedRef)
	}
}

type policyOccupancy struct {
	GPUCount       int   `json:"gpu_count"`
	EstimatedVRAM  int64 `json:"estimated_vram_bytes"`
	EstimatedRAM   int64 `json:"estimated_ram_bytes"`
	DeclaredVRAM   int64 `json:"declared_min_vram_bytes"`
	DeclaredRAM    int64 `json:"declared_min_ram_bytes"`
	VRAMHeadroomMi int64 `json:"vram_headroom_mib"`
}

type policyImpact struct {
	Model          string `json:"model"`
	State          string `json:"resident"`
	Policy         string `json:"policy"`
	ActiveRequests int    `json:"active_requests"`
	Protected      bool   `json:"protected"`
}

type modelPolicyView struct {
	Model              string          `json:"model"`
	Policy             string          `json:"policy"`
	PolicyPersisted    bool            `json:"policy_persisted"`
	ResidentPersisted  bool            `json:"resident_persisted"`
	PolicyUpdatedAt    *time.Time      `json:"policy_updated_at,omitempty"`
	State              string          `json:"state"`
	Preload            string          `json:"preload"`
	Devices            []string        `json:"devices,omitempty"`
	ActiveRequests     int             `json:"active_requests"`
	CanStop            bool            `json:"can_stop"`
	StopBlockedReason  string          `json:"stop_blocked_reason,omitempty"`
	EstimatedOccupancy policyOccupancy `json:"estimated_occupancy"`
	AffectedModels     []policyImpact  `json:"affected_models"`
}

type policyUpdateRequest struct {
	Model  string `json:"model"`
	Policy string `json:"policy"`
}

type modelActionRequest struct {
	Model string `json:"model"`
}

// requireVersionedModel validates the full namespace/model:version form used
// by policy and lifecycle operations.
func requireVersionedModel(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("model is required")
	}
	ns, name, version, err := modelref.Split(raw)
	if err != nil || ns == "" || name == "" || version == "" {
		return "", errors.New("model must be a full versioned id: namespace/model:version")
	}
	return raw, nil
}

// resolvePolicyTarget resolves a full model id local-first, falling back to
// the normal management resolver (catalog/alias cache).
func (s *Server) resolvePolicyTarget(ctx context.Context, r *http.Request, requested string) (ResolvedModel, *gatewayFailure) {
	if local, ok := s.localPolicyModel(ctx, requested); ok {
		return local, nil
	}
	return s.resolveManagementModelRequest(ctx, r, requested, "", false)
}

func (s *Server) localPolicyModel(ctx context.Context, requested string) (ResolvedModel, bool) {
	ns, name, version, err := modelref.Split(requested)
	if err != nil || ns == "" || name == "" || version == "" {
		return ResolvedModel{}, false
	}
	modelName := ns + "/" + name
	deviceTag := modelref.DeviceTag(s.deviceQueryID(ctx))
	if local, ok := modelview.LocalModel(requested, deviceTag); ok {
		return ResolvedModel{
			Requested: requested, ModelName: local.ModelName, Ref: local.Ref,
			Version: local.ModelVersion, Source: "cache",
		}, true
	}
	if s.Source != nil {
		if models, err := s.Source.Models(ctx); err == nil {
			for _, m := range models {
				id := m.ModelID
				if id == "" {
					id = modelview.PublicModelID(m)
				}
				if id != requested && m.Ref != requested {
					continue
				}
				refStr := m.Ref
				if refStr == "" {
					refStr = m.BundleRef
				}
				ver := m.ModelVersion
				if ver == "" {
					ver = version
				}
				return ResolvedModel{
					Requested: requested, ModelName: modelName, Ref: refStr,
					Owner: ns, Name: name, Version: ver, Source: "cache",
				}, true
			}
		}
	}
	for _, refStr := range s.localModelRefs(requested) {
		return ResolvedModel{
			Requested: requested, ModelName: modelName, Ref: refStr,
			Owner: ns, Name: name, Version: version, Source: "cache",
		}, true
	}
	return ResolvedModel{}, false
}

func (s *Server) policyView(ctx context.Context, requested, refStr string) modelPolicyView {
	view := modelPolicyView{
		Model:             requested,
		Policy:            policyOnDemand,
		PolicyPersisted:   true,
		ResidentPersisted: false,
		State:             residentStopped,
		Preload:           s.preloads().state(refStr),
		AffectedModels:    []policyImpact{},
	}
	if e, ok := s.policies().entry(requested); ok {
		if e.Policy == policyOnDemand || e.Policy == policyResident {
			view.Policy = e.Policy
		}
		if !e.UpdatedAt.IsZero() {
			t := e.UpdatedAt
			view.PolicyUpdatedAt = &t
		}
	}
	if s.Scheduler != nil {
		if st, ok := s.Scheduler.States()[refStr]; ok {
			view.State = st.State
			view.Devices = append([]string(nil), st.Devices...)
			view.ActiveRequests = st.ActiveRequests
		}
	}
	if view.State == residentStopped && s.preloads().state(refStr) == preloadAbsent && s.assetsReady(ctx, refStr) {
		view.Preload = preloadReady
	}
	backgroundBusy := s.Manager != nil && s.Manager.InferenceBusy(refStr)
	switch {
	case view.ActiveRequests > 0:
		view.StopBlockedReason = "active_requests"
	case backgroundBusy:
		view.StopBlockedReason = "background_busy"
	}
	view.CanStop = view.State != residentStopped && view.State != residentStopping && view.StopBlockedReason == ""
	if info, err := s.inspectRef(refStr); err == nil {
		headroom := s.vramHeadroomMiB()
		res := info.Manifest.Resources()
		minVRAM, minRAM, gpuCount := res.MinVRAMMiB, res.MinRAMMiB, res.GPUCount
		if info.Manifest == nil {
			minVRAM, minRAM, gpuCount = info.MinVRAMMiB, info.MinRAMMiB, info.GPUCount
		}
		if gpuCount < 1 {
			gpuCount = 1
		}
		need := vramNeedMiB(minVRAM, headroom)
		view.EstimatedOccupancy = policyOccupancy{
			GPUCount:       gpuCount,
			EstimatedVRAM:  need * 1024 * 1024,
			EstimatedRAM:   minRAM * 1024 * 1024,
			DeclaredVRAM:   minVRAM * 1024 * 1024,
			DeclaredRAM:    minRAM * 1024 * 1024,
			VRAMHeadroomMi: headroom,
		}
	}
	if s.Scheduler != nil {
		for ref, st := range s.Scheduler.States() {
			if ref == refStr {
				continue
			}
			policy := policyOnDemand
			if e, ok := s.policies().entry(st.Model); ok {
				policy = e.Policy
			} else if e, ok := s.policies().entry(ref); ok {
				policy = e.Policy
			}
			view.AffectedModels = append(view.AffectedModels, policyImpact{
				Model: st.Model, State: st.State, Policy: policy,
				ActiveRequests: st.ActiveRequests,
				Protected:      s.policies().isProtectedRef(ref),
			})
		}
	}
	sort.Slice(view.AffectedModels, func(i, j int) bool { return view.AffectedModels[i].Model < view.AffectedModels[j].Model })
	return view
}

func (s *Server) modelPolicy(w http.ResponseWriter, r *http.Request) {
	s.bindPolicyProtection()
	requested := strings.TrimSpace(r.URL.Query().Get("model"))
	if requested == "" {
		models := make([]modelPolicyView, 0)
		seen := map[string]bool{}
		for _, e := range s.policies().snapshot() {
			models = append(models, s.policyView(r.Context(), e.Model, e.Ref))
			seen[e.Model] = true
		}
		if s.Scheduler != nil {
			for ref, st := range s.Scheduler.States() {
				model := st.Model
				if model == "" {
					model = modelIDForRef(ref)
				}
				if seen[model] {
					continue
				}
				models = append(models, s.policyView(r.Context(), model, ref))
				seen[model] = true
			}
		}
		sort.Slice(models, func(i, j int) bool { return models[i].Model < models[j].Model })
		writeJSON(w, http.StatusOK, map[string]any{
			"models":           models,
			"policy_persisted": true,
		})
		return
	}
	model, err := requireVersionedModel(requested)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	resolved, fail := s.resolvePolicyTarget(r.Context(), r, model)
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, s.policyView(r.Context(), model, resolved.Ref))
}

func (s *Server) setModelPolicy(w http.ResponseWriter, r *http.Request) {
	s.bindPolicyProtection()
	var req policyUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
		return
	}
	model, err := requireVersionedModel(req.Model)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	policy := strings.ToLower(strings.TrimSpace(req.Policy))
	if policy != policyOnDemand && policy != policyResident {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "policy must be on_demand or resident",
		})
		return
	}
	resolved, fail := s.resolvePolicyTarget(r.Context(), r, model)
	if fail != nil {
		fail.write(w)
		return
	}
	if _, err := s.policies().set(model, resolved.Ref, policy); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	s.bindPolicyProtection()
	serverLogf("policy %s: %s", model, policy)
	writeJSON(w, http.StatusOK, s.policyView(r.Context(), model, resolved.Ref))
}

func (s *Server) warmModel(w http.ResponseWriter, r *http.Request) {
	s.bindPolicyProtection()
	var req modelActionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
		return
	}
	model, err := requireVersionedModel(req.Model)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	resolved, fail := s.resolvePolicyTarget(r.Context(), r, model)
	if fail != nil {
		fail.write(w)
		return
	}
	refStr := resolved.Ref
	info, err := s.inspectRef(refStr)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := s.checkPreloadVRAM(info); err != nil {
		s.recordDiagnostic(DiagnosticEvent{
			Level: "error", Kind: "resource", Event: "resource_shortage", Model: model,
			Message: err.Error(), Details: map[string]any{"operation": "warm", "reason": reasonResourceExhausted},
		})
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": err.Error(), "code": "no_placement", "reason": reasonResourceExhausted,
			"model": model, "affected_models": s.policyView(r.Context(), model, refStr).AffectedModels,
		})
		return
	}
	if info.Manifest != nil {
		inv := s.placementInventory(r.Context())
		need := placementFor(refStr, info.Manifest, inv, inv.CUDATag, s.vramHeadroomMiB())
		applyCPUPolicy(&need, s.CPUFallback == "disabled")
		if len(need.GPUs) == 0 && !need.CPUAdmitted {
			reason := need.Reason
			if reason == "" {
				reason = reasonResourceExhausted
			}
			evictable := s.Scheduler != nil && s.Scheduler.HasEvictable(refStr)
			if reason != reasonResourceExhausted || !evictable {
				view := s.policyView(r.Context(), model, refStr)
				s.recordDiagnostic(DiagnosticEvent{
					Level: "error", Kind: "resource", Event: "resource_shortage", Model: model,
					Message: fmt.Sprintf("cannot warm model: %s", reason),
					Details: map[string]any{"operation": "warm", "reason": reason, "code": "no_placement"},
				})
				writeJSON(w, http.StatusConflict, map[string]any{
					"error": fmt.Sprintf("cannot warm model: %s", reason), "code": "no_placement",
					"reason": reason, "model": model, "affected_models": view.AffectedModels,
				})
				return
			}
		}
	}
	if s.Scheduler != nil && s.Scheduler.ReadyResident(refStr) {
		writeJSON(w, http.StatusOK, map[string]any{
			"model": model, "resident": residentReady, "warmed": true,
		})
		return
	}
	if s.Jobs == nil || s.Scheduler == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "scheduler is not configured"})
		return
	}
	if existing := s.runningJob("warm", model); existing != "" {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"model": model, "resident": residentStarting, "job_id": existing, "state": "running",
		})
		return
	}
	modelName, modelVersion := modelIdentityForRequest(model, refStr)
	deviceTag := modelref.DeviceTag(s.deviceQueryID(r.Context()))
	job := s.startWarmJob(model, refStr, modelName, modelVersion, deviceTag)
	s.invalidateWSSnapshots()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"model": model, "resident": residentStarting, "job_id": job.ID, "state": "running",
	})
}

// startWarmJob starts a retryable warm job. The retry closure is idempotent:
// when a warm job for the same model is already running it returns that job
// instead of starting a duplicate, and the dependency preload job reuses the
// same download intent.
func (s *Server) startWarmJob(model, refStr, modelName, modelVersion, deviceTag string) *Job {
	run := func(ctx context.Context, emit func(JobProgress)) error {
		emit(JobProgress{Phase: "preload", Message: "checking model assets"})
		ready, preloadJobID, err := s.ensurePreload(ctx, model, refStr, modelName, modelVersion, deviceTag, false, false)
		if err != nil {
			return err
		}
		if !ready {
			emit(JobProgress{Phase: "preload", Message: "preparing model assets"})
			if err := s.waitJobDone(ctx, preloadJobID); err != nil {
				return err
			}
		}
		emit(JobProgress{Phase: "load", Message: "starting model"})
		if err := s.Scheduler.Warm(ctx, refStr); err != nil {
			return err
		}
		emit(JobProgress{Phase: "load", Message: "model ready"})
		return nil
	}
	retry := func() (string, error) {
		if existing := s.runningJob("warm", model); existing != "" {
			return existing, nil
		}
		job := s.startWarmJob(model, refStr, modelName, modelVersion, deviceTag)
		return job.ID, nil
	}
	return s.Jobs.StartProgressWithRetry(context.Background(), "warm", model, run, retry)
}

func (s *Server) runningJob(typ, model string) string {
	if s.Jobs == nil {
		return ""
	}
	s.Jobs.mu.Lock()
	defer s.Jobs.mu.Unlock()
	for id, j := range s.Jobs.jobs {
		if j.Type == typ && j.Model == model && j.state() == "running" {
			return id
		}
	}
	return ""
}

func (s *Server) waitJobDone(ctx context.Context, jobID string) error {
	if jobID == "" || s.Jobs == nil {
		return nil
	}
	j, ok := s.Jobs.Get(jobID)
	if !ok {
		return fmt.Errorf("job %s not found", jobID)
	}
	select {
	case <-j.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	j.mu.Lock()
	state, errText := j.State, j.Error
	j.mu.Unlock()
	if state != "done" {
		if errText != "" {
			return errors.New(errText)
		}
		return fmt.Errorf("job %s ended in state %s", jobID, state)
	}
	return nil
}

func (s *Server) releaseModel(w http.ResponseWriter, r *http.Request) {
	s.bindPolicyProtection()
	var req modelActionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
		return
	}
	model, err := requireVersionedModel(req.Model)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	resolved, fail := s.resolvePolicyTarget(r.Context(), r, model)
	if fail != nil {
		fail.write(w)
		return
	}
	refStr := resolved.Ref
	active := 0
	if s.Scheduler != nil {
		active = s.Scheduler.ActiveRequests(refStr)
	}
	if active > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "model has active requests; wait for them to finish before releasing",
			"code":  "active_requests", "model": model, "active_requests": active,
		})
		return
	}
	if s.Manager != nil && s.Manager.InferenceBusy(refStr) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "model has background work in progress", "code": "background_busy", "model": model,
		})
		return
	}
	wasResident := s.Scheduler != nil && s.Scheduler.Resident(refStr)
	if s.Scheduler != nil && wasResident {
		if err := s.Scheduler.ReleaseResident(refStr); err != nil {
			status := http.StatusInternalServerError
			code := "release_failed"
			if errors.Is(err, ErrActiveRequests) {
				status, code = http.StatusConflict, "active_requests"
			} else if errors.Is(err, ErrBackgroundBusy) {
				status, code = http.StatusConflict, "background_busy"
			}
			writeJSON(w, status, map[string]any{"error": err.Error(), "code": code, "model": model})
			return
		}
	}
	preload := s.preloads().state(refStr)
	if preload == preloadAbsent && s.assetsReady(r.Context(), refStr) {
		preload = preloadReady
	}
	s.invalidateWSSnapshots()
	writeJSON(w, http.StatusOK, map[string]any{
		"model": model, "released": wasResident, "resident": residentStopped,
		"preload": preload, "files_retained": true,
	})
}
