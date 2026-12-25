package runtimepod

import (
	"testing"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
)

// The domain mirrors three CRD vocabularies as plain strings, because it may
// import no CRD type. This pins each mirror to the value it copies, so a CRD
// edit that renames one fails here instead of silently changing a rule.
func TestTheDomainMirrorsTheCRDVocabulary(t *testing.T) {
	for name, pair := range map[string][2]string{
		"ContextOnVolume": {domain.ContextOnVolume, string(agentopsv1alpha1.ContextOnVolume)},
		"ContextExternal": {domain.ContextExternal, string(agentopsv1alpha1.ContextExternal)},
		"ContextNone":     {domain.ContextNone, string(agentopsv1alpha1.ContextNone)},
		"RepoAuthSSH":     {domain.RepoAuthSSH, string(agentopsv1alpha1.RepoAuthSSH)},
		"RepoAuthHTTPS":   {domain.RepoAuthHTTPS, string(agentopsv1alpha1.RepoAuthHTTPS)},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s: domain says %q, the CRD says %q", name, pair[0], pair[1])
		}
	}
}
