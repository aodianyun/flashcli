package cli

import "testing"

func TestPeelHostFlags(t *testing.T) {
	hf := peelHostFlags([]string{"bundles/x", "--checkpoint", "/ck", "--quiet", "--prompt", "hi"})
	if hf.Ref != "bundles/x" || hf.Checkpoint != "/ck" || !hf.Quiet {
		t.Fatalf("unexpected: %+v", hf)
	}
	hf = peelHostFlags([]string{"ref", "--mtp-checkpoint=/m", "--no-auto-install", "-h"})
	if hf.MTPCheckpoint != "/m" || !hf.NoAutoInstall || !hf.WantsHelp {
		t.Fatalf("unexpected: %+v", hf)
	}
	if hf := peelHostFlags([]string{"--help"}); hf.Ref != "" || !hf.WantsHelp {
		t.Fatalf("help-only: %+v", hf)
	}
	if hf := peelHostFlags([]string{"ref", "--quiet=true", "--no-auto-install=true"}); !hf.Quiet || !hf.NoAutoInstall {
		t.Fatalf("boolean =true flags: %+v", hf)
	}
	if hf := peelHostFlags([]string{"--", "bundles/x", "--quiet"}); hf.Ref != "bundles/x" || hf.Quiet {
		t.Fatalf("-- terminator: %+v", hf)
	}
}

func TestParseFlagsSkipsHostFlags(t *testing.T) {
	got := parseFlags([]string{"bundles/x", "--checkpoint", "/ck", "--prompt", "hi", "--use-fp8"})
	if got["prompt"] != "hi" {
		t.Fatalf("prompt = %v", got["prompt"])
	}
	if got["use-fp8"] != true {
		t.Fatalf("use-fp8 = %v", got["use-fp8"])
	}
	if _, ok := got["checkpoint"]; ok {
		t.Fatalf("checkpoint should be skipped: %v", got)
	}
}

func TestParseFlagsValuesAndTerminator(t *testing.T) {
	got := parseFlags([]string{"ref", "--state", "-1.0", "--prompt", "-hello", "--use-fp8", "-q", "--done", "hi", "--", "--ignored"})
	if got["state"] != "-1.0" {
		t.Fatalf("negative numeric value = %v", got["state"])
	}
	if got["prompt"] != "-hello" {
		t.Fatalf("single-dash string value = %v", got["prompt"])
	}
	if got["use-fp8"] != true {
		t.Fatalf("short flag must not become the previous flag value: %v", got)
	}
	if got["done"] != "hi" {
		t.Fatalf("done = %v", got["done"])
	}
	if _, ok := got["ignored"]; ok {
		t.Fatalf("flags after -- must not be parsed: %v", got)
	}
}
