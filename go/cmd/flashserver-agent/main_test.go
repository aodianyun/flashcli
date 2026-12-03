package main

import "testing"

func TestParseControlMode(t *testing.T) {
	cases := []struct {
		raw     string
		want    uint32
		wantErr bool
	}{
		{"", 0o644, false},
		{"0600", 0o600, false},
		{"640", 0o640, false},
		{"0644", 0o644, false},
		{"0666", 0, true},
		{"0640x", 0, true},
	}
	for _, tc := range cases {
		got, err := parseControlMode(tc.raw)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%q: err = %v", tc.raw, err)
		}
		if err == nil && uint32(got) != tc.want {
			t.Fatalf("%q: mode = %o, want %o", tc.raw, got, tc.want)
		}
	}
}

func TestValidateLoopback(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "127.0.0.1:9999", "[::1]:0", "localhost:0"} {
		if err := validateLoopback(addr); err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
	}
	for _, addr := range []string{"0.0.0.0:0", "[::]:0", "192.168.1.2:0", "example.com:0", "bad"} {
		if err := validateLoopback(addr); err == nil {
			t.Fatalf("%s: expected an error", addr)
		}
	}
}
