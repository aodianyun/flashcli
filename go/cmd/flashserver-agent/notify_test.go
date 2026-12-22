package main

import (
	"testing"
	"time"
)

func TestWatchdogInterval(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"", 0},
		{"   ", 0},
		{"9000000", 3 * time.Second},
		{"6000000", 2 * time.Second},
		{"300000", time.Second},
		{"0", 0},
		{"-1", 0},
		{"bad", 0},
	} {
		if got := parseWatchdogInterval(tc.raw); got != tc.want {
			t.Fatalf("parseWatchdogInterval(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestControlModeAcceptsGroupReadable(t *testing.T) {
	if _, err := parseControlMode("0640"); err != nil {
		t.Fatal(err)
	}
}
