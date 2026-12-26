package handler

import (
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/addressing"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/expectedrefs"
)

// Rules answers the module's pure queries: they read no object, so the handler
// holds nothing.
type Rules struct{}

// ParseAddressing parses a chat text for the addressed form (domain/addressing).
func (Rules) ParseAddressing(q contract.ParseAddressing) (contract.Addressing, error) {
	cmd, ok := addressing.Parse(q.Text)
	if !ok {
		return contract.Addressing{}, nil
	}
	return contract.Addressing{Parsed: true, Pipeline: cmd.Pipeline, Rest: cmd.Rest}, nil
}

// ExpectedRefs names the references a pod's specs hold and the message that
// says so (domain/expectedrefs).
func (Rules) ExpectedRefs(q contract.ExpectedRefs) (contract.ExpectedRefsNamed, error) {
	src := expectedrefs.Sources{
		RepoAuthSecret: q.RepoAuthSecret, RawConfigMap: q.RawConfigMap, RawSecret: q.RawSecret,
	}
	for _, refs := range q.Env {
		list := make([]expectedrefs.EnvRef, 0, len(refs))
		for _, r := range refs {
			list = append(list, expectedrefs.EnvRef{Secret: r.Secret, ConfigMap: r.ConfigMap})
		}
		src.Env = append(src.Env, list)
	}
	secrets, configMaps := expectedrefs.Collect(src)
	message, ok := expectedrefs.Message(q.ConversationsNamespace, secrets, configMaps)
	return contract.ExpectedRefsNamed{Present: ok, Message: message}, nil
}
