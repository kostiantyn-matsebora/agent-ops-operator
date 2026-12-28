package domain

import (
	"fmt"
	"slices"
	"strings"
)

// CheckSharedRepos is per-repo-scoping's own readiness rule: a `repos`
// selector needs a workspace owner checking out two or more repositories,
// and every named one among them. Duplicated from the conversations
// module's identical check (sharedrepos.go) rather than imported — a module
// is reached through its contract only (layering.md), and this rule runs at
// a different time (static Ready, not invoke) for a different reason
// (readiness feedback before a slot is ever spent).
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
// stays inside a `repos` selector that also applies to it.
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
// exceeds the API server's CEL cost budget, so this runs at reconcile
// instead.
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
