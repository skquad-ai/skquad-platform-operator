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

package controller

import (
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/httpproxy"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/k8smcp"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/skquadoperator"
)

// Kubernetes will not let a controller grant a right it does not itself
// hold. The operator writes RBAC for two other components, so every rule
// it writes has to appear in its own ClusterRole as well -- the one
// generated from the markers on Reconcile into config/rbac/role.yaml.
//
// Nothing in envtest enforces that: the test client is cluster-admin, and
// so was every out-of-cluster run during development. The gap only shows
// when the operator runs in the cluster under its own ServiceAccount, and
// then it shows as a phase that never completes. Hence this test, which
// compares what the operator grants against what it holds.
var _ = Describe("RBAC escalation", func() {
	var held []rbacv1.PolicyRule

	BeforeEach(func() {
		held = operatorOwnRules()
	})

	It("holds every rule it grants the skquad operator", func() {
		p := &platformv1alpha1.SkquadPlatform{}
		p.Name = "esc"
		p.Spec.Profile = platformv1alpha1.ProfileStandard
		for _, want := range skquadoperator.Rules(p) {
			expectCovered(held, want)
		}
	})

	It("holds every rule it grants the agent workspace role", func() {
		for _, want := range skquadoperator.AgentWorkspaceRules() {
			expectCovered(held, want)
		}
	})

	It("holds every rule it grants the http proxy", func() {
		for _, want := range httpproxy.CallersRules() {
			expectCovered(held, want)
		}
	})

	It("holds every rule it grants the k8s mcp server", func() {
		for _, want := range k8smcp.ReaderRules() {
			expectCovered(held, want)
		}
		for _, want := range k8smcp.ArgoRules([]string{"demo-app"}) {
			expectCovered(held, want)
		}
	})

	It("holds every rule it grants the api server over quarantined workloads", func() {
		for _, want := range components.ApiServerStatusRules("esc-browser-service") {
			expectCovered(held, want)
		}
	})

	It("holds every rule it grants the skquad operator over browser workloads", func() {
		for _, want := range components.BrowserWorkloadRules() {
			expectCovered(held, want)
		}
	})
})

// operatorOwnRules reads the ClusterRole generated from the kubebuilder
// markers. Reading the generated file rather than restating the rules is
// the point: a marker that was never added fails the test.
func operatorOwnRules() []rbacv1.PolicyRule {
	GinkgoHelper()

	path := filepath.Join("..", "..", "config", "rbac", "role.yaml")
	raw, err := os.ReadFile(path)
	Expect(err).NotTo(HaveOccurred(), "generated role.yaml should exist; run `make manifests`")

	var role rbacv1.ClusterRole
	Expect(yaml.Unmarshal(raw, &role)).To(Succeed())
	Expect(role.Rules).NotTo(BeEmpty())
	return role.Rules
}

// expectCovered asserts that each (group, resource, verb) the operator
// grants is held somewhere in its own rules. It checks the triple rather
// than whole rules, because the two are grouped differently and matching
// rule-for-rule would fail on formatting alone.
func expectCovered(held []rbacv1.PolicyRule, want rbacv1.PolicyRule) {
	GinkgoHelper()

	for _, group := range want.APIGroups {
		for _, resource := range want.Resources {
			for _, verb := range want.Verbs {
				Expect(holds(held, group, resource, verb, want.ResourceNames)).To(BeTrue(),
					fmt.Sprintf("the operator grants %q on %q (group %q) but does not hold it; "+
						"add a +kubebuilder:rbac marker on Reconcile and run `make manifests`",
						verb, resource, group))
			}
		}
	}
}

func holds(held []rbacv1.PolicyRule, group, resource, verb string, names []string) bool {
	for _, rule := range held {
		if !contains(rule.APIGroups, group) || !contains(rule.Resources, resource) {
			continue
		}
		if !contains(rule.Verbs, verb) && !contains(rule.Verbs, rbacv1.VerbAll) {
			continue
		}
		// A rule pinned to named objects grants only those. To cover a
		// grant the operator holds either an unpinned rule, or one pinned
		// to at least the same names.
		if len(rule.ResourceNames) > 0 && !coversNames(rule.ResourceNames, names) {
			continue
		}
		return true
	}
	return false
}

func coversNames(have, want []string) bool {
	if len(want) == 0 {
		return false
	}
	for _, w := range want {
		if !contains(have, w) {
			return false
		}
	}
	return true
}

func contains(haystack []string, needle string) bool {
	for _, h := range haystack {
		if h == needle {
			return true
		}
	}
	return false
}

// findCondition returns the condition of this type, or nil.
func findCondition(conditions []metav1.Condition, condType string) *metav1.Condition {
	for i := range conditions {
		if conditions[i].Type == condType {
			return &conditions[i]
		}
	}
	return nil
}
