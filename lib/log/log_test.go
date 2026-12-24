package log

import "testing"

func TestSanitizeText(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "hello", "hello"},
		{"empty", "", ""},
		{"lf", "a\nb", "a_b"},
		{"cr", "a\rb", "a_b"},
		{"crlf", "a\r\nb", "a__b"},
		{"forged line", "ok\nERROR forged", "ok_ERROR forged"},
		{"tab kept", "a\tb", "a\tb"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := SanitizeText(c.in); got != c.want {
				t.Fatalf("SanitizeText(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
