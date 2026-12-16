package gpu

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestMonitorCachesStaticAndRefreshesDynamic(t *testing.T) {
	var staticCalls, dynamicCalls atomic.Int64
	m := &Monitor{
		ttl: 10 * time.Millisecond,
		staticProbe: func(context.Context) ([]Device, error) {
			staticCalls.Add(1)
			return []Device{{Index: 0, Name: "RTX", Vendor: "nvidia", Kind: "cuda", MemoryTotal: 100, nvmlHandle: 1}}, nil
		},
		dynamicProbe: func(_ context.Context, static []Device) ([]Device, error) {
			n := dynamicCalls.Add(1)
			out := append([]Device(nil), static...)
			out[0].MemoryFree = int64(50 - n)
			return out, nil
		},
		fallbackProbe: func(context.Context) ([]Device, error) { return nil, errors.New("fallback") },
	}
	now := time.Now()
	m.now = func() time.Time { return now }

	a, err := m.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if staticCalls.Load() != 1 {
		t.Fatalf("static calls = %d, want 1", staticCalls.Load())
	}
	if dynamicCalls.Load() != 2 {
		t.Fatalf("dynamic calls = %d, want 2", dynamicCalls.Load())
	}
	if a[0].MemoryFree == b[0].MemoryFree {
		t.Fatalf("dynamic memory was cached: %d == %d", a[0].MemoryFree, b[0].MemoryFree)
	}
	now = now.Add(15 * time.Millisecond)
	if _, err := m.Devices(context.Background()); err != nil {
		t.Fatal(err)
	}
	if staticCalls.Load() != 2 {
		t.Fatalf("static calls after TTL = %d, want 2", staticCalls.Load())
	}
}

func TestMonitorFallsBackWhenNVMLUnavailable(t *testing.T) {
	m := &Monitor{
		staticProbe: func(context.Context) ([]Device, error) { return nil, errors.New("no nvml") },
		fallbackProbe: func(context.Context) ([]Device, error) {
			return []Device{{Index: 0, Name: "fallback", MemoryFree: 7}}, nil
		},
	}
	got, err := m.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "fallback" {
		t.Fatalf("devices = %+v", got)
	}
}

func TestMonitorRefreshesUnifiedSharedMemory(t *testing.T) {
	var staticCalls atomic.Int64
	total := int64(128 << 30)
	avail := int64(100 << 30)
	m := &Monitor{
		ttl: time.Hour,
		staticProbe: func(context.Context) ([]Device, error) {
			staticCalls.Add(1)
			return []Device{{Index: 0, Name: "NVIDIA GB10", Vendor: "nvidia", Kind: "cuda", UnifiedMemory: true}}, nil
		},
		dynamicProbe: func(_ context.Context, static []Device) ([]Device, error) {
			return append([]Device(nil), static...), nil
		},
		memoryProbe: func() MemorySnapshot {
			return MemorySnapshot{Total: total, Available: avail, Used: total - avail}
		},
	}
	a, err := m.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a[0].MemoryTotal != total || a[0].MemoryFree != avail {
		t.Fatalf("first unified memory = %+v", a[0])
	}
	avail = 90 << 30
	b, err := m.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b[0].MemoryFree != 90<<30 || b[0].MemoryUsed != 38<<30 {
		t.Fatalf("refreshed unified memory = %+v", b[0])
	}
	if staticCalls.Load() != 1 {
		t.Fatalf("static probe calls = %d, want 1", staticCalls.Load())
	}
}

func TestMonitorFallbackFillsUnifiedSharedMemory(t *testing.T) {
	m := &Monitor{
		staticProbe: func(context.Context) ([]Device, error) { return nil, errors.New("no nvml") },
		fallbackProbe: func(context.Context) ([]Device, error) {
			return []Device{{Index: 0, Name: "Unified SoC", Vendor: "nvidia", Kind: "cuda", UnifiedMemory: true}}, nil
		},
		memoryProbe: func() MemorySnapshot {
			return MemorySnapshot{Total: 64 << 30, Available: 40 << 30, Used: 24 << 30}
		},
	}
	got, err := m.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].MemoryTotal != 64<<30 || got[0].MemoryFree != 40<<30 || got[0].MemoryUsed != 24<<30 {
		t.Fatalf("fallback unified memory = %+v", got)
	}
}

func TestMonitorDynamicFailureInvalidatesStaticAndFallsBack(t *testing.T) {
	var staticCalls atomic.Int64
	m := &Monitor{
		staticProbe: func(context.Context) ([]Device, error) {
			staticCalls.Add(1)
			return []Device{{Index: 0, Name: "RTX", nvmlHandle: 1}}, nil
		},
		dynamicProbe: func(context.Context, []Device) ([]Device, error) {
			return nil, errors.New("handle invalid")
		},
		fallbackProbe: func(context.Context) ([]Device, error) {
			return []Device{{Index: 0, Name: "fallback"}}, nil
		},
	}
	got, err := m.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Name != "fallback" {
		t.Fatalf("devices = %+v", got)
	}
	if staticCalls.Load() < 2 {
		t.Fatalf("static probe retried %d times, want at least 2", staticCalls.Load())
	}
}
