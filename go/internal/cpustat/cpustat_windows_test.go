//go:build windows

package cpustat

import (
	"context"
	"strings"
	"testing"
)

// Real Windows adapter acceptance: CPU facts and usage must not fall through
// to Linux /proc files. This is a thin OS-boundary test, not business policy.
func TestWindowsCPUAdapter(t *testing.T) {
	st := Static(context.Background())
	t.Logf("Windows CPU: %+v", st)
	if strings.TrimSpace(st.Model) == "" {
		t.Fatal("Windows CPU model is empty")
	}
	if st.Threads <= 0 {
		t.Fatalf("Windows CPU threads = %d", st.Threads)
	}
	if st.PhysicalCores <= 0 || st.PhysicalCores > st.Threads {
		t.Fatalf("Windows physical cores = %d, threads = %d", st.PhysicalCores, st.Threads)
	}
	if st.MHz <= 0 {
		t.Fatalf("Windows CPU MHz = %v", st.MHz)
	}
	cur, err := Counters()
	if err != nil {
		t.Fatalf("Windows CPU counters: %v", err)
	}
	if len(cur) != st.Threads+1 || cur[0].Total == 0 {
		t.Fatalf("Windows CPU counters = %+v", cur)
	}
	one, five, fifteen := LoadAvg()
	t.Logf("Windows load averages: %v/%v/%v", one, five, fifteen)
	if one < 0 || five < 0 || fifteen < 0 {
		t.Fatalf("Windows load averages = %v/%v/%v", one, five, fifteen)
	}
}
