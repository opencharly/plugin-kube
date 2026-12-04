package kube

import "encoding/json"

// kindclusterspec.go — this plugin's OWN view of the `kindcluster:` cluster template, and of
// the `kubernetes:` policy body it projects for the Kustomize generator.
//
// The authored `#Kubernetes` / `#Kindcluster` bodies live in the CUE module of the plugin that
// SERVES the kinds (plugin-substrate), so no contract Go type carries them. The wire is opaque:
// the template body arrives as raw JSON and `#KubernetesGenerateKustomizeRequest.ClusterJSON`
// is a bytes field — so only the fields this plugin reads, and the keys it projects, need a
// home, and this is it.
//
// The kinds' own CUE bodies declare the full surface; these structs carry exactly the fields
// this plugin reads, with the authored JSON tags, and the policy it projects as the authored
// bytes.

// kindclusterSpec is the kindcluster body this plugin provisions from.
type kindclusterSpec struct {
	Box               string `json:"box"`
	KubeconfigContext string `json:"kubeconfig_context"`
	// The cluster policy: the #ClusterPolicy fields #Kindcluster embeds.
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

// clusterPolicyView is plugin-substrate's #ClusterPolicy — the DESIGN.cue #KubernetesFields
// policy both cluster kinds write (default, admission_policy, storage, ingress, label,
// annotation). This plugin reads none of it, so each field rides as the authored bytes and
// the generator decodes them. #Kindcluster embeds #ClusterPolicy and carries no `kubeconfig`
// or `kubevirt` (the def is closed), so the projection has neither to carry.
type clusterPolicyView struct {
	Default         json.RawMessage `json:"default,omitempty"`
	AdmissionPolicy json.RawMessage `json:"admission_policy,omitempty"`
	Storage         json.RawMessage `json:"storage,omitempty"`
	Ingress         json.RawMessage `json:"ingress,omitempty"`
	Label           json.RawMessage `json:"label,omitempty"`
	Annotation      json.RawMessage `json:"annotation,omitempty"`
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
