package kube

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestClusterBodyForGenerator_SendsTheAuthoredBody pins that the generator receives the authored
// `kubernetes:` body — its policy keys at the top level — and not the resolve envelope, which
// nests that body under `raw`.
func TestClusterBodyForGenerator_SendsTheAuthoredBody(t *testing.T) {
	authored := `{"box":"","kubeconfig_context":"vm-lab","label":{"team":"lab"},"default":{"placement":{"namespace":"apps"}}}`
	got, err := clusterBodyForGenerator(&spec.ResolvedKubernetes{KubeconfigContext: "vm-lab", Raw: spec.RawBody(authored)})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(got, &body); err != nil {
		t.Fatalf("generator input is not a JSON object: %v", err)
	}
	for _, key := range []string{"label", "default"} {
		if _, ok := body[key]; !ok {
			t.Errorf("generator input carries no top-level %q: %s", key, got)
		}
	}
	if string(got) != authored {
		t.Errorf("generator input = %s, want the authored body %s", got, authored)
	}
}

// TestClusterBodyForGenerator_RefusesAnEmptyBody: an envelope with no authored body is an error,
// never an empty cluster policy.
func TestClusterBodyForGenerator_RefusesAnEmptyBody(t *testing.T) {
	if _, err := clusterBodyForGenerator(&spec.ResolvedKubernetes{KubeconfigContext: "vm-lab"}); err == nil {
		t.Fatal("an envelope with no authored body was accepted")
	}
}
