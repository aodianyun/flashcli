//go:build windows

package ref

import "testing"

func TestParseLocalWindowsPath(t *testing.T) {
	for _, raw := range []string{
		`C:\work\bundles\qwen_nvfp4`,
		`C:/work/bundles/qwen_nvfp4@qwen36`,
		`\\server\share\qwen_nvfp4`,
	} {
		p, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse(%q): %v", raw, err)
		}
		wantVariant := ""
		if raw == `C:/work/bundles/qwen_nvfp4@qwen36` {
			wantVariant = "qwen36"
		}
		if !p.Local || p.Name != "qwen_nvfp4" || p.Variant != wantVariant {
			t.Fatalf("Parse(%q) = %+v", raw, p)
		}
	}
}
