package domain

import (
	"fmt"
	"slices"
	"strings"
)

// CheckSharedWorkingDir says whether a sharing member can start in workingDir of
// its owner's checkout. A repository has a directory of its own only when the
// owner checks out two or more: a single one is the workspace root itself.
func CheckSharedWorkingDir(workingDir string, ownerRepositories []string) error {
	if len(ownerRepositories) >= 2 && slices.Contains(ownerRepositories, workingDir) {
		return nil
	}
	return fmt.Errorf("workingDir %q needs a workspace owner checking out two or more repositories including it, owner has [%s]",
		workingDir, strings.Join(ownerRepositories, ", "))
}
