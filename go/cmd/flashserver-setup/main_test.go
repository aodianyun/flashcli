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
		{[]string{"upgrade", "--target-version", "1.0.14"}, "upgrade", []string{"--target-version", "1.0.14"}},
		{[]string{"upgrade-agent"}, "upgrade-agent", []string{}},
		{[]string{"uninstall", "--remove-cli"}, "uninstall", []string{"--remove-cli"}},
		{[]string{"bogus"}, "", []string{"bogus"}},
	}
	for _, tc := range cases {
		action, rest := splitAction(tc.args)
		if action != tc.action || !reflect.DeepEqual(rest, tc.rest) {
			t.Fatalf("splitAction(%v) = %q, %v; want %q, %v", tc.args, action, rest, tc.action, tc.rest)
		}
	}
}
