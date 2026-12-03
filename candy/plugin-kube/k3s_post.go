package kube

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/loaderkit"
	"github.com/opencharly/sdk/vmshared"
	"github.com/opencharly/spec/spec"
	"k8s.io/client-go/tools/clientcmd"
)

// k3s_post.go — the k3s POST-PROVISION finalization (S3, FINAL/K5 unit 6, Cutover-B
// S3): relocated from charly/k3s_post.go. Runs after the deploy's artifact retrieval
// pulled a k3s-server candy's kubeconfig to
// ~/.cache/charly/clusters/<artifact-key>/kubeconfig.yaml (the artifact retrieval
// itself STAYS core — it walks the deploy's declared candy artifacts over the SAME
// executor the deploy used, unrelated to k3s specifically).
//
// Two things happen here that the generic artifact-retrieve pipeline cannot:
//  1. rewrite the retrieved kubeconfig's GUEST-local server URL (127.0.0.1:6443) to
//     the HOST port the deployment publishes that guest port on (DESIGN D-PUB-1), so
//     `kubectl`/`kube:` checks reach the API from the host. The published ports are
//     the deploy's realized `publication` records (per-host state) joined with the
//     endpoints its AUTHORED node provides (deploykit.PublishedGuestPorts). Both reads
//     are PLUGIN-SIDE — see deployVMForwards' own doc comment for why the state read
//     CANNOT go through a direct deploykit.LoadDeployConfigForRead call from this
//     out-of-process plugin (an R10 bed regression this file once had).
//  2. merge the (rewritten) kubeconfig into ~/.kube/config under a context named
//     after the deploy — the clientcmd merge (mergeKubeconfig, merge.go) called
//     directly, no separate host round-trip.
//
// Dispatched from candy/plugin-fleet/secrets_artifacts.go's k3sPostProvision (the
// register-hint handler run after the deploy dispatch) via exec.InvokeProvider("verb","kube") —
// a broker-carrying Invoke, so this Invoke has a reverse-channel broker for the
// HostBuild("config-resolve") leg above plus the kind:vm entity's own self-load leg.

// k3sPostProvisionParams is the {method: "k3s-post-provision", artifact_key,
// deploy_name, vm_entity} plugin_input this method decodes (params.KubeInput's
// ArtifactKey / DeployName / VmEntity fields — CUE-sourced, schema/kube.cue).
// ArtifactKey is now the per-deploy DOMAIN-scoped identity (task #18); VmEntity
// carries the SHARED kind:vm entity name separately (a different identity space
// deployVMForwards needs to resolve the entity's DECLARED port-forward template).
type k3sPostProvisionParams struct {
	ArtifactKey string
	DeployName  string
	VmEntity    string
}

// k3sPostProvision runs the post-provision steps for a k3s-server deploy. No-op
// (pass, no message) when the retrieved kubeconfig path does not exist (e.g. because
// the candy did not actually include k3s-server, or the artifact retrieve was
// skipped by --dry-run).
func k3sPostProvision(ctx context.Context, exec *sdk.Executor, p k3sPostProvisionParams) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home: %w", err)
	}
	safe := kit.SanitizeDeployName(p.ArtifactKey)
	retrieved := filepath.Join(home, ".cache", "charly", "clusters", safe, "kubeconfig.yaml")
	if _, err := os.Stat(retrieved); err != nil {
		// Not a k3s-server deploy, or retrieve was skipped. Nothing to do.
		return "", nil
	}

	// The retrieved kubeconfig carries k3s's GUEST-local server URL (127.0.0.1:6443);
	// the host reaches the in-guest API only through the VM's host:guest
	// port-forward. Rewrite the server to the host-forwarded port so `kubectl`/
	// `kube:` checks work host-side (without this, kubectl dials 127.0.0.1:6443 →
	// connection refused). The port-forward allocation is keyed by the DEPLOY
	// identity; the SHARED entity (VmEntity, task #18 — no longer derivable from
	// the now-domain-scoped ArtifactKey) resolves the VM spec.
	if err := rewriteK3sServerToForward(ctx, exec, retrieved, p.VmEntity, p.DeployName); err != nil {
		return "", fmt.Errorf("rewriting k3s kubeconfig server to the forwarded port: %w", err)
	}

	contextName := safe
	msg, err := mergeKubeconfig(retrieved, contextName)
	if err != nil {
		return "", fmt.Errorf("merging kubeconfig into ~/.kube/config: %w", err)
	}
	return fmt.Sprintf("k3s cluster %q registered — kubectl --context=%s get nodes (%s)", p.ArtifactKey, contextName, msg), nil
}

// rewriteK3sServerToForward rewrites the retrieved kubeconfig's server URL, mapping the
// guest-local k3s API port to the host port the deployment publishes it on. A non-VM deploy
// (vmEntity == "") is a no-op: its kubeconfig's server is already host-reachable. A VM deploy
// whose kubeconfig server port is not among its published guest ports is REFUSED, rather than
// merging a guest-local server. A server port published on the same host port is accepted
// unchanged.
func rewriteK3sServerToForward(ctx context.Context, exec *sdk.Executor, retrievedPath, vmEntity, deployName string) error {
	published, err := deployVMForwards(ctx, exec, vmEntity, deployName)
	if err != nil {
		return err
	}
	if vmEntity == "" {
		// pod/local (non-VM) k3s-server deploys: the kubeconfig's server is already host-reachable.
		return nil
	}
	guestToHost := make(map[string]string, len(published))
	for guest, host := range published {
		guestToHost[guest] = strconv.Itoa(host)
	}
	data, err := os.ReadFile(retrievedPath)
	if err != nil {
		return err
	}
	servers, err := kubeconfigServerPorts(data)
	if err != nil {
		return err
	}
	for _, port := range servers {
		if _, ok := guestToHost[port]; ok {
			continue
		}
		// A VM deploy whose kubeconfig server port no publication covers (no `provide: endpoint`
		// for it, or a name that does not join a realized publication) would merge the
		// guest-local server — the silent fallback this function exists to prevent. Refuse it.
		guests := make([]string, 0, len(guestToHost))
		for g := range guestToHost {
			guests = append(guests, g)
		}
		sort.Strings(guests)
		return fmt.Errorf("vm deploy %q publishes no host port for its kubeconfig's server port %s (published guest ports: %v); provide the API endpoint (e.g. k8s-api on 6443) so it is published, rather than merge a guest-local kubeconfig", deployName, port, guests)
	}
	out := deploykit.RewriteServerPorts(string(data), guestToHost)
	return os.WriteFile(retrievedPath, []byte(out), 0o600)
}

// deployVMForwards returns the guest ports a VM deploy publishes, each with its realized host
// port (guest → host). The two identities are DISTINCT and must not be conflated (the #65 bug,
// preserved from the core original; re-separated onto the wire by task #18):
//   - deployName (the per-DEPLOY identity, e.g. "check-k8s-deploy-cluster") names the AUTHORED
//     deploy node whose `provide: endpoint` declares the guest ports (k3s's `k8s-api` on 6443),
//     and — as VmDomainIdentity(deployName) — keys the per-host STATE entry carrying the
//     realized `publication` records;
//   - vmEntity (the SHARED kind:vm entity, e.g. "k3s-vm") lets the authored lookup resolve a
//     deploy reached through its `from:` ref.
//
// Both reads are PLUGIN-SIDE (the project self-load via loaderkit.LoadUnifiedViaExecutor, the
// state via loaderkit.LoadHostDeployConfigViaExecutor) — NEVER a direct
// deploykit.LoadDeployConfigForRead call: that helper degrades to an EMPTY config whenever
// deploykit.DeployStateHost is nil, which it ALWAYS is inside this out-of-process plugin, so a
// direct call silently found nothing every time (an R10 bed regression this file once had:
// check-k8s-deploy's kubeconfig kept the guest-local :6443). A deploy that names a vm entity
// but whose project or state cannot be read is LOUD, never a silent guest-local kubeconfig.
func deployVMForwards(ctx context.Context, exec *sdk.Executor, vmEntity, deployName string) (map[string]int, error) {
	if vmEntity == "" {
		// pod/local (non-VM) k3s-server deploys — no VM publications to consult.
		return nil, nil
	}
	dir, derr := hostProjectDir(ctx, exec, deployName)
	if derr != nil {
		return nil, fmt.Errorf("resolving the project dir for %q (needed to read its vm deploy %q): %w", deployName, vmEntity, derr)
	}
	provide, perr := authoredDeployProvide(ctx, exec, dir, deployName, vmEntity)
	if perr != nil {
		return nil, fmt.Errorf("reading the authored deploy %q (vm %q): %w", deployName, vmEntity, perr)
	}
	domainID := vmshared.VmDomainIdentity(deployName)
	records, rerr := hostDeployPublication(ctx, exec, domainID)
	if rerr != nil {
		return nil, fmt.Errorf("reading the realized publications of %q: %w", domainID, rerr)
	}
	if len(records) == 0 {
		// A realized vm deploy always publishes at least its ssh, so an empty record means the
		// deploy was never realized (or its state is unreadable) — refuse rather than merge a
		// guest-local kubeconfig.
		return nil, fmt.Errorf("vm deploy %q has no realized publications in its state (deploy it first)", domainID)
	}
	return deploykit.PublishedGuestPorts(records, provide), nil
}

// authoredDeployProvide returns the `provide:` the deploy's AUTHORED node declares — the
// endpoints its publications name. A package var (test seam) so the forwards tests stub the
// project self-load instead of faking the multi-leg loader chain.
var authoredDeployProvide = func(ctx context.Context, exec *sdk.Executor, dir, deployName, vmEntity string) (*spec.Provide, error) {
	uf, ok, err := loaderkit.LoadUnifiedViaExecutor(ctx, exec, dir)
	if err != nil {
		return nil, err
	}
	if !ok || uf == nil {
		return nil, fmt.Errorf("no project at %q", dir)
	}
	node, found, ferr := deploykit.FindVmDeployNode(uf.Deploy, deployName, vmEntity)
	if ferr != nil {
		return nil, ferr
	}
	if !found {
		return nil, fmt.Errorf("deploy %q is not in the project at %q", deployName, dir)
	}
	return node.Provide, nil
}

// hostDeployPublication returns the realized `publication` records of the per-host deploy entry
// keyed by the deploy identity. A package var (test seam).
var hostDeployPublication = func(ctx context.Context, exec *sdk.Executor, key string) (map[string]spec.PublicationRecord, error) {
	dc, err := loaderkit.LoadHostDeployConfigViaExecutor(ctx, exec)
	if err != nil {
		return nil, err
	}
	entry, _ := dc.LookupKey(key)
	return entry.Publication, nil
}

// kubeconfigServerPorts returns the port of every cluster server a kubeconfig names, read with
// client-go's own loader — the one kubeconfig reader this plugin uses (merge.go). A server that
// names no port, or a kubeconfig with no cluster, is an error: the guard above cannot judge it.
func kubeconfigServerPorts(data []byte) ([]string, error) {
	cfg, err := clientcmd.Load(data)
	if err != nil {
		return nil, fmt.Errorf("parsing the retrieved kubeconfig: %w", err)
	}
	ports := make([]string, 0, len(cfg.Clusters))
	for name, c := range cfg.Clusters {
		u, err := url.Parse(c.Server)
		if err != nil || u.Port() == "" {
			return nil, fmt.Errorf("the retrieved kubeconfig's cluster %q server %q names no port", name, c.Server)
		}
		ports = append(ports, u.Port())
	}
	if len(ports) == 0 {
		return nil, fmt.Errorf("the retrieved kubeconfig names no cluster server")
	}
	sort.Strings(ports)
	return ports, nil
}
