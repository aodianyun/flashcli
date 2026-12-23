package cpustat

import "testing"

func TestUsageBetween(t *testing.T) {
	prev := []Counter{
		{Total: 100, Idle: 50},
		{Total: 100, Idle: 50},
		{Total: 100, Idle: 50},
	}
	cur := []Counter{
		{Total: 200, Idle: 75},
		{Total: 200, Idle: 50},
		{Total: 200, Idle: 100},
	}
	overall, cores := UsageBetween(prev, cur)
	if overall != 75 {
		t.Fatalf("overall = %v", overall)
	}
	if len(cores) != 2 || cores[0] != 100 || cores[1] != 50 {
		t.Fatalf("cores = %v", cores)
	}
}

func TestUsageBetweenMismatchAndRegressingCounters(t *testing.T) {
	overall, cores := UsageBetween([]Counter{{Total: 1, Idle: 0}}, []Counter{{Total: 2, Idle: 1}, {Total: 2, Idle: 1}})
	if overall != 0 || cores != nil {
		t.Fatalf("want zero/nil, got %v/%v", overall, cores)
	}
	overall, cores = UsageBetween([]Counter{{Total: 10, Idle: 5}}, []Counter{{Total: 10, Idle: 5}})
	if overall != 0 || len(cores) != 0 {
		t.Fatalf("unchanged counters must yield zero usage, got %v/%v", overall, cores)
	}
	// A counter that went backwards (for example a reset) is not negative usage.
	overall, cores = UsageBetween([]Counter{{Total: 10, Idle: 5}}, []Counter{{Total: 8, Idle: 4}})
	if overall != 0 || len(cores) != 0 {
		t.Fatalf("regressing counters must yield zero usage, got %v/%v", overall, cores)
	}
}

func TestNextLoadAvgMovesTowardBusyCores(t *testing.T) {
	prev := Counter{Total: 1000, Idle: 500}
	cur := Counter{Total: 2000, Idle: 800} // 70% busy over the interval
	one, five, fifteen := nextLoadAvg(prev, cur, 1, 8, 0, 0, 0)
	if one <= 0 || five <= 0 || fifteen <= 0 {
		t.Fatalf("load samples = %v/%v/%v, want positive", one, five, fifteen)
	}
	if one <= five || five <= fifteen {
		t.Fatalf("shorter windows must react faster: %v/%v/%v", one, five, fifteen)
	}
	// Zero elapsed time or non-advancing counters leave the averages unchanged.
	if a, b, c := nextLoadAvg(cur, cur, 1, 8, one, five, fifteen); a != one || b != five || c != fifteen {
		t.Fatalf("unchanged counters changed load: %v/%v/%v", a, b, c)
	}
	if a, b, c := nextLoadAvg(prev, cur, 0, 8, one, five, fifteen); a != one || b != five || c != fifteen {
		t.Fatalf("zero interval changed load: %v/%v/%v", a, b, c)
	}
}
