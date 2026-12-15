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
