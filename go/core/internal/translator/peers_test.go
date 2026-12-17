package translator

import (
	"reflect"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func peerInput(agent, template string) *HarnessInput {
	input := &HarnessInput{AgentName: "principal", AgentAnnotations: map[string]string{}, Root: &AgentInput{Template: &TemplateConfiguration{Source: &metav1.ObjectMeta{Annotations: map[string]string{}}}}}
	if agent != "" {
		input.AgentAnnotations[AgentRefsAnnotation] = agent
	}
	if template != "" {
		input.Root.Template.Source.Annotations[AgentRefsAnnotation] = template
	}
	return input
}

func TestDeclaredPeers(t *testing.T) {
	for _, test := range []struct {
		name            string
		agent, template string
		want            []string
		wantErr         string
	}{
		{name: "none"},
		{name: "agent annotation", agent: "cluster-reader", want: []string{"cluster-reader"}},
		{name: "template annotation", template: "cluster-reader, observability", want: []string{"cluster-reader", "observability"}},
		{name: "union and dedupe", agent: "b,a", template: "a,c", want: []string{"a", "b", "c"}},
		{name: "other namespace", agent: "other/cluster-reader", wantErr: "same-namespace"},
		{name: "invalid name", agent: "Bad_Name", wantErr: "not a valid Agent name"},
		{name: "self", agent: "principal", wantErr: "the Agent itself"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := DeclaredPeers(peerInput(test.agent, test.template))
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, test.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("DeclaredPeers = %v, %v; want %v", got, err, test.want)
			}
		})
	}
}

func TestDeclaredPeersInlineTemplateHasNoSource(t *testing.T) {
	input := peerInput("cluster-reader", "")
	input.Root.Template.Source = nil
	got, err := DeclaredPeers(input)
	if err != nil || !reflect.DeepEqual(got, []string{"cluster-reader"}) {
		t.Fatalf("DeclaredPeers = %v, %v", got, err)
	}
}
