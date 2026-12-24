//go:build !windows

package paths

import "testing"

func TestShortenTextUnixUserHome(t *testing.T) {
	home := "/home/alice"
	cases := []struct {
		in, want string
	}{
		{home, "~"},
		{"/home/alice/.flashcli/runtimes/x", "~/.flashcli/runtimes/x"},
		{"venv: /home/alice/.flashcli/runtimes/x/venv", "venv: ~/.flashcli/runtimes/x/venv"},
		{"(/home/alice/a), /home/alice/b", "(~/a), ~/b"},
		{"/home/alice2/x and /backup/home/alice/x", "/home/alice2/x and /backup/home/alice/x"},
		{"/home/alice/../other/file", "~/../other/file"},
		{"https://example.test/home/alice/x", "https://example.test/home/alice/x"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := shortenTextWithHome(tc.in, home); got != tc.want {
			t.Errorf("shorten(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := shortenTextWithHome("/home/alice/x", "/"); got != "/home/alice/x" {
		t.Fatalf("root home must not abbreviate: %q", got)
	}
}
