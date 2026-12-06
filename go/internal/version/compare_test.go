package version

import "testing"

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.13.20261202", "1.0.13.20261202", 0},
		{"v1.0.13.20261202", "1.0.13.20261202", 0},
		{"1.0.13", "1.0.13.20261202", -1},
		{"1.0.14", "1.0.13.20261202", 1},
		{"1.0.9", "1.0.10", -1},
		{"dev", "1.0.0", -1},
		{"", "1.0.0", -1},
		{"1.0.0", "dev", 1},
	}
	for _, tc := range cases {
		if got := Compare(tc.a, tc.b); got != tc.want {
			t.Fatalf("Compare(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestAtLeast(t *testing.T) {
	if !AtLeast("1.0.14", "1.0.13") {
		t.Fatal("1.0.14 should be >= 1.0.13")
	}
	if AtLeast("1.0.12", "1.0.13") {
		t.Fatal("1.0.12 should not be >= 1.0.13")
	}
	if AtLeast("dev", "1.0.13") {
		t.Fatal("dev should not satisfy a numeric minimum")
	}
	if !AtLeast("dev", "") {
		t.Fatal("an empty minimum accepts dev")
	}
}
