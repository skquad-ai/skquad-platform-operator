/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

// ToolGatewaySpec defines the desired state of ToolGateway.
type ToolGatewaySpec struct {
	ComponentSpec `json:",inline"`

	// Enabled overrides the profile. nil follows it. The gateway and its
	// fence canary come and go together, except that the canary is left out
	// when the platform runs without NetworkPolicy (see spec.networkPolicy).
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// InternalTokenSecret holds the token the API server presents to the
	// gateway's internal API.
	// +optional
	InternalTokenSecret *SecretKeyRef `json:"internalTokenSecret,omitempty"`

	// ClusterCIDRs are carved out of the gateway's public egress allowance.
	// NetworkPolicy can only allow, so "reach the internet but nothing
	// inside the cluster" has to be written as 0.0.0.0/0 minus these.
	//
	// The defaults are k3s's. On a cluster that uses different ranges they
	// are wrong, and the gateway will not reach Ready: the fence canary
	// proves the carve-out by trying to reach a pod IP, so a wrong range
	// shows up as a gateway that never becomes Ready rather than as a
	// gateway with no fence.
	// +kubebuilder:default={"10.42.0.0/16","10.43.0.0/16"}
	// +optional
	ClusterCIDRs []string `json:"clusterCIDRs,omitempty"`

	// FenceCanary sizes the probe target that proves the egress fence.
	// +optional
	FenceCanary FenceCanarySpec `json:"fenceCanary,omitempty"`
}

// FenceCanarySpec sizes the fence canary: a listener the gateway tries to
// reach on 80 and 443, which it must fail to reach. The gateway reports
// its fence applied only when both are blocked, so the canary is what
// turns "we wrote a NetworkPolicy" into "the NetworkPolicy works".
//
// With no reachable canary the probe is inconclusive, and the gateway goes
// NotReady rather than serving with an unproven fence. That is why there
// is more than one replica by default.
type FenceCanarySpec struct {
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=2
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`

	// DrainSeconds keeps a terminating canary accepting connections, so a
	// planned restart cannot be read as a blocked dial and report a fence
	// that is not there.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=15
	// +optional
	DrainSeconds *int32 `json:"drainSeconds,omitempty"`
}
