package main

import (
	"strings"
	"testing"
)

func TestParseUnit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		in      string
		wantErr string
	}{
		{"a unit with a run id and a lease", `{"runId":"r1","leaseMs":30000,"prompt":"p"}`, ""},
		{"no run id", `{"leaseMs":30000}`, "no runId"},
		{"no lease", `{"runId":"r1"}`, "leaseMs"},
		{"a zero lease", `{"runId":"r1","leaseMs":0}`, "leaseMs"},
		{"not JSON", `nope`, "decode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, err := parseUnit([]byte(tc.in))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || u.RunID != "r1" || u.LeaseMs != 30000 || string(u.Raw) != tc.in {
				t.Fatalf("unit %+v err %v: the raw unit must be kept as sent", u, err)
			}
		})
	}
}

func TestSanitizeRemovesControlCharacters(t *testing.T) {
	t.Parallel()
	if got := sanitize("a\r\nb\x00c"); got != "a b c" {
		t.Fatalf("sanitize = %q", got)
	}
}

func FuzzParseUnit(f *testing.F) {
	f.Add(`{"runId":"r","leaseMs":1}`)
	f.Add(`[]`)
	f.Fuzz(func(t *testing.T, in string) {
		if u, err := parseUnit([]byte(in)); err == nil && (u.RunID == "" || u.LeaseMs <= 0) {
			t.Fatalf("accepted an unsupervisable unit %+v", u)
		}
	})
}
