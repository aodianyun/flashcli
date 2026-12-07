package deviceid

import (
	"strings"
	"testing"
)

func TestTagIsStableAndOpaque(t *testing.T) {
	if got := Tag(""); got != "" {
		t.Fatalf("empty id tag = %q", got)
	}
	if got := Tag("   "); got != "" {
		t.Fatalf("blank id tag = %q", got)
	}
	a := Tag("flc_test_device")
	if a != Tag("  flc_test_device  ") {
		t.Fatalf("tag is not trimmed/stable: %q vs %q", a, Tag("  flc_test_device  "))
	}
	if len(a) != 16 || strings.Contains(a, "flc_") {
		t.Fatalf("tag = %q, want a 16-char opaque digest", a)
	}
	if a == Tag("flc_other_device") {
		t.Fatalf("different ids share tag %q", a)
	}
}
