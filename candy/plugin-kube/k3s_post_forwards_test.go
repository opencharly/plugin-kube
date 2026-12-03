package kube

import (
	"context"
	"encoding/json"
	"errors"
	"gopkg.in/yaml.v3"
	"os"
	"strings"
	"testing"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// fakeExecutorServiceClient is a minimal pb.ExecutorServiceClient test double: every method
// panics EXCEPT HostBuild, which dispatches by req.Kind to the ONE canned reply this test needs —
// "deploy-plugins-connect" (a canned project dir; deployVMForwards resolves it unconditionally
// now, K-wave W3a A3-phase-2). The authored-node read + the realized-publication read are both
// stubbed via package vars (authoredDeployProvide, hostDeployPublication — k3s_post.go) instead
// of faked through HostBuild — a single HostBuild-kind stub cannot canned-reply the multi-leg
// loaderkit.LoadUnifiedViaExecutor chain the real loaderkit helpers now drive (mirrors
// candy/plugin-deploy-pod's loadProjectVolume/saveDeploy stub pattern, R3). This is enough to
// drive deployVMForwards end-to-end without a real host reverse-channel broker.
type fakeExecutorServiceClient struct {
	// Embedded so every RPC this test does not implement panics on use (nil interface).
	pb.ExecutorServiceClient
	projectDir string
	// connectErr, when set, makes the deploy-plugins-connect leg FAIL — the
	// project-dir-resolve failure the loud-fail contract must surface instead of
	// degrading to "" and merging a guest-local kubeconfig.
	connectErr error
}

func (f *fakeExecutorServiceClient) HostBuild(_ context.Context, in *pb.HostBuildRequest, _ ...grpc.CallOption) (*pb.HostBuildReply, error) {
	switch in.GetKind() {
	case "deploy-plugins-connect":
		if f.connectErr != nil {
			return nil, f.connectErr
		}
		b, err := json.Marshal(spec.DeployPluginsConnectReply{Dir: f.projectDir})
		if err != nil {
			return nil, err
		}
		return &pb.HostBuildReply{ResultJson: b}, nil
	default:
		panic("fakeExecutorServiceClient.HostBuild: unexpected kind " + in.GetKind())
	}
}

// stubAuthoredProvide replaces authoredDeployProvide (the project self-load of the deploy's
// authored node) with a canned reply, restored via t.Cleanup.
func stubAuthoredProvide(t *testing.T, provide *spec.Provide, err error) {
	t.Helper()
	orig := authoredDeployProvide
	authoredDeployProvide = func(context.Context, *sdk.Executor, string, string, string) (*spec.Provide, error) {
		return provide, err
	}
	t.Cleanup(func() { authoredDeployProvide = orig })
}

// stubPublication replaces hostDeployPublication (the per-host state read) with a canned reply.
func stubPublication(t *testing.T, records map[string]spec.PublicationRecord) {
	t.Helper()
	orig := hostDeployPublication
	hostDeployPublication = func(context.Context, *sdk.Executor, string) (map[string]spec.PublicationRecord, error) {
		return records, nil
	}
	t.Cleanup(func() { hostDeployPublication = orig })
}

// k8sAPIProvide is a vm deploy node's `provide: {endpoint: {k8s-api: {port: 6443}}}`.
func k8sAPIProvide(t *testing.T) *spec.Provide {
	t.Helper()
	var node spec.DeployNode
	if err := yaml.Unmarshal([]byte("provide:\n  endpoint:\n    k8s-api: {port: 6443, transport: tcp, protocol: http}\n"), &node); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	return node.Provide
}

// TestDeployVMForwards_ReadsPublicationsPluginSide is the regression test for the R10
// check-k8s-deploy bed failure class: the state read must go through the PLUGIN-SIDE loader
// (never deploykit.LoadDeployConfigForRead, which is always empty in an out-of-process plugin).
// The guest ports come from the authored node's endpoints (plus the guest's ssh), the host
// ports from the realized publication records (D-PUB-3).
func TestDeployVMForwards_ReadsPublicationsPluginSide(t *testing.T) {
	stubAuthoredProvide(t, k8sAPIProvide(t), nil)
	stubPublication(t, map[string]spec.PublicationRecord{
		"k8s-api": {Address: "127.0.0.1", Port: 34325, Mode: "auto"},
		"ssh":     {Address: "127.0.0.1", Port: 41022, Mode: "derived"},
	})
	exec := sdk.NewInProcExecutor(&fakeExecutorServiceClient{projectDir: "/proj"})

	got, err := deployVMForwards(context.Background(), exec, "k3s-vm", "rca-deploy4")
	if err != nil {
		t.Fatalf("deployVMForwards: %v", err)
	}
	if len(got) != 2 || got["6443"] != 34325 || got["22"] != 41022 {
		t.Fatalf("deployVMForwards = %v, want 6443→34325 and 22→41022", got)
	}
}

// TestDeployVMForwards_NoRealizedPublication_ErrorsLoudly: when the deploy's state carries no
// publication (the vm was never realized), the function refuses rather than let the kubeconfig
// keep the guest-local :6443.
func TestDeployVMForwards_NoRealizedPublication_ErrorsLoudly(t *testing.T) {
	stubAuthoredProvide(t, k8sAPIProvide(t), nil)
	stubPublication(t, nil)
	exec := sdk.NewInProcExecutor(&fakeExecutorServiceClient{projectDir: "/proj"})

	if _, err := deployVMForwards(context.Background(), exec, "k3s-vm", "rca-deploy4"); err == nil || !strings.Contains(err.Error(), "no realized publications") {
		t.Fatalf("deployVMForwards: want a no-realized-publications error, got %v", err)
	}
}

// TestDeployVMForwards_EmptyVmEntity_NoOp is the regression test for task #18 (the k3s
// shared-entity clobber fix): now that ArtifactKey is domain-scoped and no longer parseable as
// "vm:<entity>", deployVMForwards takes the shared kind:vm entity name as an EXPLICIT parameter
// (VmEntity, threaded separately over the wire) instead of stripping a "vm:" prefix off the
// artifact key. A pod/local k3s-server deploy (or any caller that never resolved an entity) ships
// an empty vmEntity — this must short-circuit to a clean no-op (nil, nil), never dial the host
// reverse channel (the fake client here panics on any HostBuild call, proving no call was made).
func TestDeployVMForwards_EmptyVmEntity_NoOp(t *testing.T) {
	exec := sdk.NewInProcExecutor(&fakeExecutorServiceClient{})

	resolved, err := deployVMForwards(context.Background(), exec, "", "check-local")
	if err != nil {
		t.Fatalf("deployVMForwards: want nil error for an empty vmEntity, got %v", err)
	}
	if resolved != nil {
		t.Fatalf("deployVMForwards: want a nil result for an empty vmEntity, got %v", resolved)
	}
}

// TestDeployVMForwards_ProjectDirResolveFails_ErrorsLoudly pins the RCA fix (opencharly/
// plugin-kube#9): a vm deploy MUST resolve its project dir (its authored node lives there). A
// failure there can no longer degrade to "" (which made rewriteK3sServerToForward a no-op and
// merged a kubeconfig still pointing at the guest-local 127.0.0.1:6443) — it errors loudly.
func TestDeployVMForwards_ProjectDirResolveFails_ErrorsLoudly(t *testing.T) {
	exec := sdk.NewInProcExecutor(&fakeExecutorServiceClient{connectErr: errors.New("host seam down")})

	_, err := deployVMForwards(context.Background(), exec, "k3s-vm", "rca-deploy4")
	if err == nil {
		t.Fatal("deployVMForwards: want an error when the project-dir resolve fails, got nil (the silent-swallow class)")
	}
	if !strings.Contains(err.Error(), "resolving the project dir") {
		t.Fatalf("error must name the project-dir resolve, got: %v", err)
	}
}

// TestDeployVMForwards_AuthoredDeployUnreadable_ErrorsLoudly: when the deploy's authored node
// cannot be read, the function errors rather than return nothing and merge a guest-local
// kubeconfig.
func TestDeployVMForwards_AuthoredDeployUnreadable_ErrorsLoudly(t *testing.T) {
	stubAuthoredProvide(t, nil, errors.New("deploy \"rca-deploy4\" is not in the project"))
	exec := sdk.NewInProcExecutor(&fakeExecutorServiceClient{projectDir: "/proj"})

	_, err := deployVMForwards(context.Background(), exec, "k3s-vm", "rca-deploy4")
	if err == nil || !strings.Contains(err.Error(), "reading the authored deploy") {
		t.Fatalf("deployVMForwards: want an authored-deploy error, got %v", err)
	}
}

// TestRewriteK3sServer_UnpublishedServerPort_ErrorsLoudly: a VM deploy whose publications do not
// cover the kubeconfig's server port (only ssh is published) is refused, instead of silently
// merging the guest-local server.
func TestRewriteK3sServer_UnpublishedServerPort_ErrorsLoudly(t *testing.T) {
	stubAuthoredProvide(t, nil, nil) // the authored node provides no k8s-api endpoint
	stubPublication(t, map[string]spec.PublicationRecord{
		"ssh": {Address: "127.0.0.1", Port: 41022, Mode: "derived"},
	})
	exec := sdk.NewInProcExecutor(&fakeExecutorServiceClient{projectDir: "/proj"})
	kc := t.TempDir() + "/kubeconfig.yaml"
	orig := "apiVersion: v1\nclusters:\n- cluster:\n    server: https://127.0.0.1:6443\n  name: default\n"
	if err := os.WriteFile(kc, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	err := rewriteK3sServerToForward(context.Background(), exec, kc, "k3s-vm", "rca-deploy4")
	if err == nil || !strings.Contains(err.Error(), "publishes no host port for its kubeconfig's server") {
		t.Fatalf("rewriteK3sServerToForward = %v, want a refusal naming the unpublished server port", err)
	}
	if b, _ := os.ReadFile(kc); string(b) != orig {
		t.Fatalf("kubeconfig changed on refusal:\n%s", b)
	}
}

// TestRewriteK3sServer_PublishedServerPort_Rewrites: the happy path the guard must not break.
func TestRewriteK3sServer_PublishedServerPort_Rewrites(t *testing.T) {
	stubAuthoredProvide(t, k8sAPIProvide(t), nil)
	stubPublication(t, map[string]spec.PublicationRecord{
		"k8s-api": {Address: "127.0.0.1", Port: 34325, Mode: "derived"},
		"ssh":     {Address: "127.0.0.1", Port: 41022, Mode: "derived"},
	})
	exec := sdk.NewInProcExecutor(&fakeExecutorServiceClient{projectDir: "/proj"})
	kc := t.TempDir() + "/kubeconfig.yaml"
	if err := os.WriteFile(kc, []byte("apiVersion: v1\nclusters:\n- cluster:\n    server: https://127.0.0.1:6443\n  name: default\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rewriteK3sServerToForward(context.Background(), exec, kc, "k3s-vm", "rca-deploy4"); err != nil {
		t.Fatalf("rewriteK3sServerToForward: %v", err)
	}
	if b, _ := os.ReadFile(kc); !strings.Contains(string(b), "server: https://127.0.0.1:34325") {
		t.Fatalf("kubeconfig not rewritten to the published port:\n%s", b)
	}
}

// TestRewriteK3sServer_PublishedSamePort_Accepted: a publication whose host port equals the
// guest port (6443 → 6443) leaves the kubeconfig's server correct as written. The guard must
// test the server port's membership in the published ports, not infer "unpublished" from an
// unchanged rewrite.
func TestRewriteK3sServer_PublishedSamePort_Accepted(t *testing.T) {
	stubAuthoredProvide(t, k8sAPIProvide(t), nil)
	stubPublication(t, map[string]spec.PublicationRecord{
		"k8s-api": {Address: "127.0.0.1", Port: 6443, Mode: "derived"},
		"ssh":     {Address: "127.0.0.1", Port: 41022, Mode: "derived"},
	})
	exec := sdk.NewInProcExecutor(&fakeExecutorServiceClient{projectDir: "/proj"})
	kc := t.TempDir() + "/kubeconfig.yaml"
	orig := "apiVersion: v1\nclusters:\n- cluster:\n    server: https://127.0.0.1:6443\n  name: default\n"
	if err := os.WriteFile(kc, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rewriteK3sServerToForward(context.Background(), exec, kc, "k3s-vm", "rca-deploy4"); err != nil {
		t.Fatalf("rewriteK3sServerToForward = %v, want the same-port publication accepted", err)
	}
	if b, _ := os.ReadFile(kc); !strings.Contains(string(b), "server: https://127.0.0.1:6443") {
		t.Fatalf("kubeconfig server changed for a same-port publication:\n%s", b)
	}
}

// TestRewriteK3sServer_PortlessServer_Refused: a server URL that names no port cannot be judged
// against the published ports, so it is refused rather than merged unchecked.
func TestRewriteK3sServer_PortlessServer_Refused(t *testing.T) {
	stubAuthoredProvide(t, k8sAPIProvide(t), nil)
	stubPublication(t, map[string]spec.PublicationRecord{
		"k8s-api": {Address: "127.0.0.1", Port: 34325, Mode: "derived"},
	})
	exec := sdk.NewInProcExecutor(&fakeExecutorServiceClient{projectDir: "/proj"})
	kc := t.TempDir() + "/kubeconfig.yaml"
	if err := os.WriteFile(kc, []byte("apiVersion: v1\nclusters:\n- cluster:\n    server: https://k3s.internal\n  name: default\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rewriteK3sServerToForward(context.Background(), exec, kc, "k3s-vm", "rca-deploy4"); err == nil {
		t.Fatal("rewriteK3sServerToForward accepted a kubeconfig server with no port, want a refusal")
	}
}
