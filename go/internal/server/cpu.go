package server

import (
	"context"

	"github.com/aodianyun/flashcli/go/internal/cpustat"
	"github.com/aodianyun/flashcli/go/internal/gpu"
)

// pollCPU refreshes the usage snapshot from the shared CPU counter adapter.
func (s *Server) pollCPU() {
	cur, err := cpustat.Counters()
	if err != nil || len(cur) == 0 {
		return
	}
	s.cpuMu.Lock()
	defer s.cpuMu.Unlock()
	if len(s.cpuPrev) == len(cur) {
		s.cpuUsage, s.cpuPerCore = cpustat.UsageBetween(s.cpuPrev, cur)
	}
	s.cpuPrev = cur
}

// cpuPayload returns the current CPU, memory and load snapshot.
func (s *Server) cpuPayload() map[string]any {
	st := cpustat.Static(context.Background())
	mem := gpu.HostMemory()
	l1, l5, l15 := cpustat.LoadAvg()
	s.cpuMu.Lock()
	usage := s.cpuUsage
	perCore := append([]float64(nil), s.cpuPerCore...)
	s.cpuMu.Unlock()
	var swapUsed int64
	if mem.SwapTotal >= mem.SwapFree {
		swapUsed = mem.SwapTotal - mem.SwapFree
	}
	if perCore == nil {
		perCore = []float64{}
	}
	return map[string]any{
		"model":               st.Model,
		"threads":             st.Threads,
		"cores":               st.PhysicalCores,
		"mhz":                 st.MHz,
		"usage_pct":           usage,
		"per_core_pct":        perCore,
		"load1":               l1,
		"load5":               l5,
		"load15":              l15,
		"mem_total_bytes":     mem.Total,
		"mem_used_bytes":      mem.Used,
		"mem_available_bytes": mem.Available,
		"swap_total_bytes":    mem.SwapTotal,
		"swap_used_bytes":     swapUsed,
	}
}
