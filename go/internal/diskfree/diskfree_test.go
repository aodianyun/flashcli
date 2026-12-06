package diskfree

import "testing"

func TestFreeReportsSpace(t *testing.T) {
	free, err := Free(t.TempDir())
	if err != nil {
		t.Fatalf("Free: %v", err)
	}
	if free <= 0 {
		t.Fatalf("free = %d, want a positive value", free)
	}
}

func TestFreeResolvesMissingPath(t *testing.T) {
	dir := t.TempDir()
	free, err := Free(dir + "/a/b/c")
	if err != nil {
		t.Fatalf("Free(missing): %v", err)
	}
	if free <= 0 {
		t.Fatalf("free = %d", free)
	}
}
