package translator

// NOTE: Planeo fork patch — the compile-time half of agent-to-agent delegation for harness agents; the
// authorization half is runtimeauth/delegation.go (same annotation). Contract in planeodev/planeo-infra
// knowledge/decisions/agent-to-agent-on-kagent-1-0-templateref-vs-declared-agentref.md (option C).

import (
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// AgentRefsAnnotation lists, comma-separated, the names of same-namespace Agents the annotated Agent (or every
// Agent of the annotated AgentTemplate) may invoke over A2A.
const AgentRefsAnnotation = "kagent.planeo.dev/agent-refs"

// DeclaredPeers returns the sorted, de-duplicated peers declared on the Agent or on its AgentTemplate. Peers are
// bare same-namespace Agent names: a namespaced entry, an invalid name, or the Agent itself is a validation error
// (the control plane would deny it anyway; failing at compile time keeps the mistake visible on the Agent).
func DeclaredPeers(input *HarnessInput) ([]string, error) {
	values := []string{input.AgentAnnotations[AgentRefsAnnotation]}
	if input.Root != nil && input.Root.Template != nil && input.Root.Template.Source != nil {
		values = append(values, input.Root.Template.Source.Annotations[AgentRefsAnnotation])
	}
	var peers []string
	for _, value := range values {
		for _, entry := range strings.Split(value, ",") {
			peer := strings.TrimSpace(entry)
			if peer == "" {
				continue
			}
			if strings.Contains(peer, "/") {
				return nil, NewValidationError("%s entry %q must be a same-namespace Agent name, not namespace/name", AgentRefsAnnotation, peer)
			}
			if errs := validation.IsDNS1123Label(peer); len(errs) != 0 {
				return nil, NewValidationError("%s entry %q is not a valid Agent name: %s", AgentRefsAnnotation, peer, errs[0])
			}
			if peer == input.AgentName {
				return nil, NewValidationError("%s entry %q is the Agent itself", AgentRefsAnnotation, peer)
			}
			peers = append(peers, peer)
		}
	}
	slices.Sort(peers)
	return slices.Compact(peers), nil
}
