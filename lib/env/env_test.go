package env

import "testing"

func TestMust(t *testing.T) {
	var got string
	old := fatalf
	fatalf = func(format string, args ...any) { got = format }
	t.Cleanup(func() { fatalf = old })

	t.Setenv("ENVLIB_SET", "x")
	t.Setenv("ENVLIB_EMPTY", "")
	cases := []struct {
		name, key, want string
		fatal           bool
	}{
		{"set", "ENVLIB_SET", "x", false},
		{"empty is missing", "ENVLIB_EMPTY", "", true},
		{"unset is missing", "ENVLIB_UNSET", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got = ""
			if v := Must(c.key); v != c.want {
				t.Fatalf("Must = %q, want %q", v, c.want)
			}
			if (got != "") != c.fatal {
				t.Fatalf("fatal = %v, want %v", got != "", c.fatal)
			}
		})
	}
}

func TestOr(t *testing.T) {
	t.Setenv("ENVLIB_SET", "x")
	t.Setenv("ENVLIB_EMPTY", "")
	cases := []struct{ name, key, want string }{
		{"set", "ENVLIB_SET", "x"},
		{"empty falls back", "ENVLIB_EMPTY", "def"},
		{"unset falls back", "ENVLIB_UNSET", "def"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if v := Or(c.key, "def"); v != c.want {
				t.Fatalf("Or = %q, want %q", v, c.want)
			}
		})
	}
}

func TestInt(t *testing.T) {
	cases := []struct {
		name, val string
		want      int
	}{
		{"positive", "42", 42},
		{"zero kept", "0", 0},
		{"negative kept", "-3", -3},
		{"empty falls back", "", 7},
		{"garbage falls back", "abc", 7},
		{"padded falls back", " 5", 7},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("ENVLIB_INT", c.val)
			if v := Int("ENVLIB_INT", 7); v != c.want {
				t.Fatalf("Int = %d, want %d", v, c.want)
			}
		})
	}
}
