//go:build windows

package paths

import "testing"

func TestShortenTextWindowsUserHome(t *testing.T) {
	home := `C:\Users\Alice`
	cases := []struct {
		in, want string
	}{
		{home, "~"},
		{home + `\AppData\Local\flashcli\runtimes\x`, `~\AppData\Local\flashcli\runtimes\x`},
		{`venv: ` + home + `\runtimes\x\venv`, `venv: ~\runtimes\x\venv`},
		{`c:\users\alice\AppData`, `~\AppData`},
		{`C:/Users/Alice/AppData/Local/flashcli`, `~/AppData/Local/flashcli`},
		{`C:\Users\Alice2\x and D:\Users\Alice\x`, `C:\Users\Alice2\x and D:\Users\Alice\x`},
		{`C:\Users\Alice\..\Other\file`, `~\..\Other\file`},
		{`https://example.test/C:/Users/Alice/x`, `https://example.test/C:/Users/Alice/x`},
		{"", ""},
	}
	for _, tc := range cases {
		if got := shortenTextWithHome(tc.in, home); got != tc.want {
			t.Errorf("shorten(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
