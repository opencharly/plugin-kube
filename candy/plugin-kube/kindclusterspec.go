package kube

import "encoding/json"

// kindclusterspec.go — this plugin's OWN view of the `kindcluster:` cluster template, and of
// the `kubernetes:` policy body it projects for the Kustomize generator.
//
// opencharly/spec#304 unit 5 moves the authored `#Kubernetes` / `#Kindcluster` bodies (and the
// Go types generated from them) into the plugin that SERVES the kinds, so this plugin can no
// longer decode the kindcluster body into `spec.Kindcluster` nor build a `spec.Kubernetes` for
// the projection. The wire was already opaque (Cutover K): the template body arrives as raw
// JSON and `#KubernetesGenerateKustomizeRequest.ClusterJSON` is a bytes field — so only the
// SHAPES this plugin reads and writes need a home, and this is it.
//
// The kinds' own CUE bodies declare the full surface; these structs carry exactly the fields
// this plugin reads, with the authored JSON tags so the projection's JSON stays byte-identical.

// kindclusterSpec is the kindcluster body this plugin provisions from.
type kindclusterSpec struct {
	Box               string `json:"box"`
	KubeconfigContext string `json:"kubeconfig_context"`
	// The cluster policy, the SAME #ClusterPolicy fields the `kubernetes:` body writes.
	clusterPolicyView

	// engine selects the container engine kind provisions its node containers with.
	Engine string `json:"engine"`
	// node_image is the digest-pinned kind node image (kindest/node:vX@sha256:…).
	NodeImage string `json:"node_image"`
	// nodes is the cluster topology. Absent -> a single control-plane node.
	Nodes []kindclusterNodeView `json:"nodes"`
}

// kindclusterNodeView is one node in the cluster topology.
type kindclusterNodeView struct {
	Role              string                `json:"role"`
	Image             string                `json:"image"`
	ExtraPortMappings []kindPortMappingView `json:"extra_port_mappings"`
}

// kindPortMappingView maps a node port to a host port (kind extraPortMappings).
type kindPortMappingView struct {
	ContainerPort int    `json:"container_port"`
	HostPort      int    `json:"host_port"`
	ListenAddress string `json:"listen_address"`
	Protocol      string `json:"protocol"`
}

// kubernetesPolicy is the `kubernetes:` cluster-policy body the Kustomize generator consumes —
// the projection target. Its JSON tags are the authored ones, so a kindcluster template
// projects onto EXACTLY the bytes a kubernetes template would send.
type kubernetesPolicy struct {
	Box               string `json:"box"`
	KubeconfigContext string `json:"kubeconfig_context,omitempty"`
	clusterPolicyView
}

// clusterPolicyView is plugin-substrate's #ClusterPolicy (DESIGN.cue #KubernetesFields), carried
// through the projection: this plugin reads none of it, so `default:` rides verbatim and the
// generator decodes it.
type clusterPolicyView struct {
	Default         json.RawMessage   `json:"default,omitempty"`
	AdmissionPolicy []string          `json:"admission_policy,omitempty"`
	Storage         *clusterNameView  `json:"storage,omitempty"`
	Ingress         *clusterIngress   `json:"ingress,omitempty"`
	Label           map[string]string `json:"label,omitempty"`
	Annotation      map[string]string `json:"annotation,omitempty"`
}

// clusterNameView is #ClusterStorage: the provisioner a claim gets when it names none.
type clusterNameView struct {
	Name string `json:"name,omitempty"`
}

// clusterIngress is #ClusterIngress: the ingress provisioner and its cert issuer.
type clusterIngress struct {
	Name   string `json:"name,omitempty"`
	Issuer string `json:"issuer,omitempty"`
}

// kindclusterAsKubernetes projects a kindcluster cluster template onto the kubernetes policy
// body the Kustomize generator consumes — one policy surface for both cluster kinds (R3).
// Only the shared policy + identity fields carry; kindcluster's kind-specific topology
// (nodes/node_image/engine) is not part of the workload generation.
func kindclusterAsKubernetes(kc *kindclusterSpec) kubernetesPolicy {
	return kubernetesPolicy{
		Box:               kc.Box,
		KubeconfigContext: kc.KubeconfigContext,
		clusterPolicyView: kc.clusterPolicyView,
	}
}
