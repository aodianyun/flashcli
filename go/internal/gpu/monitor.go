package gpu

import (
	"context"
	"sync"
	"time"
)

const defaultStaticTTL = 30 * time.Second

// Monitor returns fresh GPU dynamic values (memory and telemetry) on every
// call while caching slow-changing device metadata. NVIDIA uses NVML in-process;
// when NVML is unavailable, the process-based probe is used as a fallback.
// The static cache refreshes on a TTL and is invalidated when a dynamic query
// fails, so device replacement/removal is discovered without spawning a probe
// per scheduler decision.
type Monitor struct {
	mu       sync.Mutex
	ttl      time.Duration
	static   []Device
	staticAt time.Time
	fallback sync.Mutex

	staticProbe   func(context.Context) ([]Device, error)
	dynamicProbe  func(context.Context, []Device) ([]Device, error)
	fallbackProbe func(context.Context) ([]Device, error)
	now           func() time.Time
}

// NewMonitor returns a monitor with the default static TTL.
func NewMonitor() *Monitor {
	return &Monitor{
		ttl:           defaultStaticTTL,
		staticProbe:   probeNVMLStatic,
		dynamicProbe:  probeNVMLDynamic,
		fallbackProbe: probeHostProcess,
		now:           time.Now,
	}
}

func (m *Monitor) nowFn() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *Monitor) ttlValue() time.Duration {
	if m.ttl > 0 {
		return m.ttl
	}
	return defaultStaticTTL
}

func (m *Monitor) staticSnapshot(ctx context.Context) ([]Device, error) {
	now := m.nowFn()
	m.mu.Lock()
	stat := m.static
	fresh := len(stat) > 0 && !m.staticAt.IsZero() && now.Sub(m.staticAt) < m.ttlValue()
	m.mu.Unlock()
	if fresh {
		return stat, nil
	}
	probe := m.staticProbe
	if probe == nil {
		probe = probeNVMLStatic
	}
	next, err := probe(ctx)
	if err != nil {
		// If static NVML initialization fails, clear any stale NVML snapshot and
		// let callers use the fallback probe.
		m.mu.Lock()
		if len(m.static) > 0 {
			m.static = nil
			m.staticAt = time.Time{}
		}
		m.mu.Unlock()
		return nil, err
	}
	m.mu.Lock()
	m.static = next
	m.staticAt = now
	m.mu.Unlock()
	return next, nil
}

// Devices returns the accelerator inventory. Dynamic fields come from a fresh
// query on every call; only static metadata is cached.
func (m *Monitor) Devices(ctx context.Context) ([]Device, error) {
	stat, err := m.staticSnapshot(ctx)
	if err == nil {
		dyn := m.dynamicProbe
		if dyn == nil {
			dyn = probeNVMLDynamic
		}
		out, derr := dyn(ctx, stat)
		if derr == nil {
			return out, nil
		}
		// A handle can become invalid after a reset/hotplug: refresh static
		// metadata once before falling back to the process probe.
		m.mu.Lock()
		m.static = nil
		m.staticAt = time.Time{}
		m.mu.Unlock()
		if stat2, serr := m.staticSnapshot(ctx); serr == nil {
			if out, derr2 := dyn(ctx, stat2); derr2 == nil {
				return out, nil
			}
		}
	}
	probe := m.fallbackProbe
	if probe == nil {
		probe = probeHostProcess
	}
	m.fallback.Lock()
	defer m.fallback.Unlock()
	return probe(ctx)
}

// ProbeHost probes the accelerator visible to the host. It prefers NVML for
// NVIDIA, then the nvidia-smi process fallback, and AMD on native Linux.
func ProbeHost(ctx context.Context) ([]Device, error) {
	return defaultMonitor.Devices(ctx)
}

var defaultMonitor = NewMonitor()
