package domain

import "testing"

func TestCheckSharedWorkingDir(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		owner []string
		ok    bool
	}{
		"owner has it among two":   {[]string{"app", "infra"}, true},
		"owner does not name it":   {[]string{"app", "docs"}, false},
		"owner's one repo is root": {[]string{"infra"}, false},
		"owner checks out no repo": {nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := CheckSharedWorkingDir("infra", tc.owner); (err == nil) != tc.ok {
				t.Fatalf("CheckSharedWorkingDir(infra, %v) = %v, want ok=%v", tc.owner, err, tc.ok)
			}
		})
	}
}
