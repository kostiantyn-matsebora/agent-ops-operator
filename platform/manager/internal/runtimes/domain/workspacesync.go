package domain

import "fmt"

// The two repository auth types a credential Secret is read for.
const (
	RepoAuthSSH   = "ssh"
	RepoAuthHTTPS = "https"
)

// RepoCredSecretKey is the Secret key a repository's credential lives under —
// the same keys the now-removed single-repository auth env read, so one Secret
// shape serves both the deprecated and the current path. "" for an auth type
// that carries no credential.
func RepoCredSecretKey(authType string) string {
	switch authType {
	case RepoAuthSSH:
		return "sshKey"
	case RepoAuthHTTPS:
		return "token"
	default:
		return ""
	}
}

// RepoCredEnvName names the credential env var for the repository at
// zero-based position idx — platform/workspace-sync/manifest.go's own
// repoCredEnv, duplicated rather than imported: the two are separate Go modules
// either side of a pod boundary and nothing should import across it.
func RepoCredEnvName(idx int) string {
	return fmt.Sprintf("REPO_CRED_%d", idx)
}
