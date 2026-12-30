package main

import (
	"reflect"
	"testing"
)

func TestRunArgsRejectsUnknownCommand(t *testing.T) {
	if code := runArgs([]string{"unistall", "--remove-cli"}); code != 2 {
		t.Fatalf("runArgs(unknown) = %d, want 2", code)
	}
}

func TestSplitAction(t *testing.T) {
	cases := []struct {
		args   []string
		action string
		rest   []string
	}{
		{nil, "install", nil},
		{[]string{"--agent"}, "install", []string{"--agent"}},
		{[]string{"install", "--agent"}, "install", []string{"--agent"}},
		{[]string{"repair", "--prefix", "/usr"}, "repair", []string{"--prefix", "/usr"}},
		{[]string{"uninstall", "--remove-cli"}, "uninstall", []string{"--remove-cli"}},
		{[]string{"refresh-device-id", "--yes"}, "refresh-device-id", []string{"--yes"}},
		{[]string{"refresh-device-id", "--preview"}, "refresh-device-id", []string{"--preview"}},
		{[]string{"reset-device-id", "--yes"}, "", []string{"reset-device-id", "--yes"}},
		{[]string{"bogus"}, "", []string{"bogus"}},
	}
	for _, tc := range cases {
		action, rest := splitAction(tc.args)
		if action != tc.action || !reflect.DeepEqual(rest, tc.rest) {
			t.Fatalf("splitAction(%v) = %q, %v; want %q, %v", tc.args, action, rest, tc.action, tc.rest)
		}
	}
}
