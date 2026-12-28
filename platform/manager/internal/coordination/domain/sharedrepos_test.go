package domain

import "testing"

func TestCheckSharedReposReadiness(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		repos []string
		owner []string
		ok    bool
	}{
		"owner has both":        {[]string{"app", "infra"}, []string{"app", "infra", "docs"}, true},
		"owner misses one":      {[]string{"app", "missing"}, []string{"app", "infra"}, false},
		"owner has only one":    {[]string{"infra"}, []string{"infra"}, false},
		"owner checks out none": {[]string{"app"}, nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := CheckSharedRepos(tc.repos, tc.owner); (err == nil) != tc.ok {
				t.Fatalf("CheckSharedRepos(%v, %v) = %v, want ok=%v", tc.repos, tc.owner, err, tc.ok)
			}
		})
	}
}

func TestCheckSharedSubPathReadiness(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		subPath string
		ok      bool
	}{
		"empty is fine":         {"", true},
		"a plain relative path": {"services/billing", true},
		"absolute is refused":   {"/etc", false},
		"bare dotdot":           {"..", false},
		"leading dotdot":        {"../escape", false},
		"trailing dotdot":       {"services/..", false},
		"embedded dotdot":       {"services/../billing", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := CheckSharedSubPath(tc.subPath); (err == nil) != tc.ok {
				t.Fatalf("CheckSharedSubPath(%q) = %v, want ok=%v", tc.subPath, err, tc.ok)
			}
		})
	}
}

func TestCheckSharedWorkingDirAgainstReposReadiness(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		workingDir string
		repos      []string
		ok         bool
	}{
		"no selector":        {"infra", nil, true},
		"no workingDir":      {"", []string{"app"}, true},
		"workingDir inside":  {"app", []string{"app", "infra"}, true},
		"workingDir outside": {"docs", []string{"app", "infra"}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := CheckSharedWorkingDirAgainstRepos(tc.workingDir, tc.repos); (err == nil) != tc.ok {
				t.Fatalf("CheckSharedWorkingDirAgainstRepos(%q, %v) = %v, want ok=%v",
					tc.workingDir, tc.repos, err, tc.ok)
			}
		})
	}
}
