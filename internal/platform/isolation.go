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

package platform

import (
	"k8s.io/apimachinery/pkg/api/meta"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

func NetworkPolicyModeOf(p *platformv1alpha1.SkquadPlatform) platformv1alpha1.NetworkPolicyMode {
	if p.Spec.NetworkPolicy == "" {
		return platformv1alpha1.NetworkPolicyRequired
	}
	return p.Spec.NetworkPolicy
}

func NetworkPoliciesCreated(p *platformv1alpha1.SkquadPlatform) bool {
	return NetworkPolicyModeOf(p) != platformv1alpha1.NetworkPolicyDisabled
}

// NetworkIsolated says whether workloads wait until NetworkPolicies work.
// Auto gives that up only once the check has failed.
func NetworkIsolated(p *platformv1alpha1.SkquadPlatform) bool {
	switch NetworkPolicyModeOf(p) {
	case platformv1alpha1.NetworkPolicyDisabled:
		return false
	case platformv1alpha1.NetworkPolicyAuto:
		return !meta.IsStatusConditionFalse(p.Status.Conditions, platformv1alpha1.ConditionNetworkPolicyEnforced)
	default:
		return true
	}
}
