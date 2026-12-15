//go:build bench

package server

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/preflight"
)

// BenchmarkSchedulerHotPath measures the scheduler/gateway hot paths that the
// hot-path optimization work targets. Run with:
//
//	go test -tags bench -run '^$' -bench '^BenchmarkSchedulerHotPath' -benchmem ./internal/server
func BenchmarkSchedulerHotPath(b *testing.B) {
	oldLog := log.Writer()
	log.SetOutput(io.Discard)
	b.Cleanup(func() { log.SetOutput(oldLog) })
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Flashcli-Active-Tasks", "1")
		w.Header().Set("X-Flashcli-Queue-Depth", "0")
		w.Header().Set("X-Flashcli-Queue-Max", "16")
		w.Header().Set("X-Flashcli-In-Flight", "1")
		w.Header().Set("X-Flashcli-State", "busy")
		w.Header().Set("X-Flashcli-Idle", "0")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-bench","object":"chat.completion","model":"child-model","choices":[]}`)
	}))
	b.Cleanup(child.Close)

	var (
		inspectCalls   atomic.Int64
		inventoryCalls atomic.Int64
	)
	m := func() *manifest.Manifest {
		mm, err := manifest.LoadData(placementManifestData(
			[]string{"sm89-cu124-linux-x86_64-py312"},
			map[string]any{"min_vram_mib": 1024},
		), b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
		return mm
	}()
	refStr := "flashcli-bundle/demo:1.0.0"
	caps := []string{"openai.chat"}
	inspect := func(string) (BundleInfo, error) {
		inspectCalls.Add(1)
		return BundleInfo{Name: "demo", EngineServe: true, Manifest: m, Capabilities: caps}, nil
	}
	inventory := func(context.Context) DeviceInventory {
		inventoryCalls.Add(1)
		return twoGPUInventory(28 << 30)
	}
	launcher := &gatewayLauncher{endpoint: child.URL}
	manager := NewManagerWithOptions(launcher, ManagerOptions{Inspect: inspect})
	scheduler := NewScheduler(manager, SchedulerOptions{
		Inspect:         inspect,
		Inventory:       inventory,
		IdleStopSeconds: 3600,
	})
	srv := &Server{
		Source:                   &flipSource{ref: refStr, caps: caps},
		Catalog:                  identityCatalog{},
		Manager:                  manager,
		Scheduler:                scheduler,
		Jobs:                     NewJobManager(),
		Puller:                   fakePuller{},
		Preload:                  newPreloadStore(b.TempDir() + "/preload.json"),
		Started:                  time.Now(),
		ResidentStartWaitSeconds: 5,
		QueueTimeoutSeconds:      0,
		AutoPull:                 true,
	}
	// flipSource.ready must be true before the first request.
	srv.Source.(*flipSource).ready.Store(true)
	handler := srv.Handler()
	body := `{"model":"` + refStr + `","messages":[{"role":"user","content":"hi"}]}`

	// Warm the resident once through the same gateway path.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		b.Fatalf("warmup gateway status=%d body=%s", rec.Code, rec.Body.String())
	}
	b.Cleanup(func() { _ = srv.Scheduler.Stop(context.Background(), refStr) })
	if got := srv.Scheduler.ActiveRequests(refStr); got != 0 {
		b.Fatalf("warmup leaked lease: %d", got)
	}

	b.Run("GatewayReadyChat", func(b *testing.B) {
		inspectCalls.Store(0)
		inventoryCalls.Store(0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
		}
		b.StopTimer()
		if b.N > 0 {
			b.ReportMetric(float64(inspectCalls.Load())/float64(b.N), "inspect/op")
			b.ReportMetric(float64(inventoryCalls.Load())/float64(b.N), "inventory/op")
		}
	})

	b.Run("SchedulerAcquireReady", func(b *testing.B) {
		inspectCalls.Store(0)
		inventoryCalls.Store(0)
		// Ensure one resident exists; keep it warm for the timed loop.
		lease, err := scheduler.Acquire(context.Background(), refStr)
		if err != nil {
			b.Fatal(err)
		}
		lease.Release()
		inspectCalls.Store(0)
		inventoryCalls.Store(0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			lease, err := scheduler.Acquire(context.Background(), refStr)
			if err != nil {
				b.Fatal(err)
			}
			lease.Release()
		}
		b.StopTimer()
		if b.N > 0 {
			b.ReportMetric(float64(inspectCalls.Load())/float64(b.N), "inspect/op")
			b.ReportMetric(float64(inventoryCalls.Load())/float64(b.N), "inventory/op")
		}
	})

	b.Run("ManagerEndpoint", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, ok := manager.Endpoint(refStr); !ok {
				b.Fatal("missing endpoint")
			}
		}
	})

	b.Run("ManifestInspectCached", func(b *testing.B) {
		dir := b.TempDir()
		data := `{
  "format": "flashcli-model-bundle",
  "format_version": 3,
  "protocol_version": 1,
  "name": "bench",
  "python_abi": "310",
  "entry": {"run": {"module": "run", "attr": "RunEngine"}},
  "python_dependencies": {"pip": []},
  "runtime": {"sm89-cu124-linux-x86_64-py310": "runtime/test"},
  "resources": {"min_vram_mib": 8192}
}`
		manifestPath := filepath.Join(dir, "flashcli-bundle.json")
		if err := os.WriteFile(manifestPath, []byte(data), 0o644); err != nil {
			b.Fatal(err)
		}
		s := &Server{gpuStaticProbe: func() *preflight.GpuInfo {
			return &preflight.GpuInfo{Vendor: "nvidia", Accel: "sm89", RuntimeTag: "124", CudaTag: "124"}
		}}
		if _, err := s.inspectBundleCached(dir); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := s.inspectBundleCached(dir); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("ManifestInspectReload", func(b *testing.B) {
		dir := b.TempDir()
		data := `{
  "format": "flashcli-model-bundle",
  "format_version": 3,
  "protocol_version": 1,
  "name": "bench",
  "python_abi": "310",
  "entry": {"run": {"module": "run", "attr": "RunEngine"}},
  "python_dependencies": {"pip": []},
  "runtime": {"sm89-cu124-linux-x86_64-py310": "runtime/test"},
  "resources": {"min_vram_mib": 8192}
}`
		if err := os.WriteFile(filepath.Join(dir, "flashcli-bundle.json"), []byte(data), 0o644); err != nil {
			b.Fatal(err)
		}
		s := &Server{gpuStaticProbe: func() *preflight.GpuInfo {
			return &preflight.GpuInfo{Vendor: "nvidia", Accel: "sm89", RuntimeTag: "124", CudaTag: "124"}
		}}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.invalidateBundleInfoCache(dir)
			if _, err := s.inspectBundleCached(dir); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("DrainWaitSnapshot", func(b *testing.B) {
		ref := "xym/demo:1.0.0"
		child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/__flashcli/drain" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"drained":true,"status":"ok","state":"draining","idle":true,"active_tasks":0,"queue_depth":0,"in_flight_requests":0,"queue_max":16,"inference_busy":false,"gated_routes":[]}`)
		}))
		b.Cleanup(child.Close)
		proc := &healthServe{fakeServe: fakeServe{ref: ref, endpoint: child.URL}, healthOK: true}
		dm := &Manager{instances: map[string]*instance{ref: {ref: ref, process: proc, healthKnown: true, healthAt: time.Now()}}}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			health, supported, err := dm.DrainWait(context.Background(), ref, time.Second)
			if err != nil || !supported || !health.Idle {
				b.Fatalf("DrainWait = %+v/%v/%v", health, supported, err)
			}
		}
	})
}
