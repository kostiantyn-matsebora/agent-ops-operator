package kernel

import (
	"fmt"
	"slices"
	"strings"
)

// CheckSharedRepos says whether a sharing member's `repos` selector resolves
// against its owner's checkout. A repository has a directory of its own only
// when the owner checks out two or more, and every named repo must be one
// the owner actually resolves.
//
// Lives here rather than in conversations/domain or coordination/domain
// because both modules need it, at two different times for two different
// reasons (conversations: invoke-time defense in depth, coordination:
// static readiness before a slot is ever spent) — and a byte-identical copy
// in each failed the CI duplication gate. Still pure: no CRD type, no I/O.
func CheckSharedRepos(repos []string, ownerRepositories []string) error {
	if len(ownerRepositories) < 2 {
		return fmt.Errorf("repos %v needs a workspace owner checking out two or more repositories, owner has [%s]",
			repos, strings.Join(ownerRepositories, ", "))
	}
	for _, name := range repos {
		if !slices.Contains(ownerRepositories, name) {
			return fmt.Errorf("repos names %q, which the workspace owner does not check out, owner has [%s]",
				name, strings.Join(ownerRepositories, ", "))
		}
	}
	return nil
}

// CheckSharedWorkingDirAgainstRepos says whether a member's own workingDir
// stays inside a `repos` selector that also applies to it — a selector
// narrows the owner's tree, and a workingDir outside it would start the
// agent somewhere it can no longer see.
func CheckSharedWorkingDirAgainstRepos(workingDir string, repos []string) error {
	if workingDir == "" || len(repos) == 0 {
		return nil
	}
	if slices.Contains(repos, workingDir) {
		return nil
	}
	return fmt.Errorf("workingDir %q is outside the repos selector [%s]", workingDir, strings.Join(repos, ", "))
}

// CheckSharedSubPath says whether a `subPath` selector is a safe
// sub-directory of the owner's tree: relative and never naming `..`. Not
// CEL on the CRD — a per-item string rule on an unbounded `agents[]`
// exceeds the API server's CEL cost budget, so this runs at reconcile and
// at invoke instead.
func CheckSharedSubPath(subPath string) error {
	if subPath == "" {
		return nil
	}
	if strings.HasPrefix(subPath, "/") || subPath == ".." || strings.Contains(subPath, "/../") ||
		strings.HasPrefix(subPath, "../") || strings.HasSuffix(subPath, "/..") {
		return fmt.Errorf("subPath %q must be relative and must not contain \"..\"", subPath)
	}
	return nil
}
