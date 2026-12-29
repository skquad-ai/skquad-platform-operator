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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/toolplane"
)

var _ = Describe("Network isolation", func() {
	const name = "netiso"
	ctx := context.Background()
	key := types.NamespacedName{Name: name, Namespace: "default"}
	named := func(n string) types.NamespacedName { return types.NamespacedName{Name: n, Namespace: "default"} }

	var recorder *events.FakeRecorder
	verdict := toolplane.Enforced
	reconcileIt := func() {
		r := &SkquadPlatformReconciler{
			Client: k8sClient, Scheme: k8sClient.Scheme(), Recorder: recorder, FenceVerdict: func(context.Context, *platformv1alpha1.SkquadPlatform) (toolplane.Verdict, error) {
				return verdict, nil
			},
		}
		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
	}
	toToolPlane := func() {
		reconcileIt()
		markPostgresReady(ctx, name)
		reconcileIt()
		markDeploymentReady(ctx, name+"-api-server")
		markDeploymentReady(ctx, name+"-llm-gateway")
		reconcileIt()
	}
	get := func() *platformv1alpha1.SkquadPlatform {
		var p platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
		return &p
	}
	enforced := func() *metav1.Condition {
		return meta.FindStatusCondition(get().Status.Conditions, platformv1alpha1.ConditionNetworkPolicyEnforced)
	}
	policies := func() []string {
		var list networkingv1.NetworkPolicyList
		Expect(k8sClient.List(ctx, &list, client.MatchingLabels{"app.kubernetes.io/instance": name})).To(Succeed())
		names := make([]string, 0, len(list.Items))
		for _, policy := range list.Items {
			names = append(names, policy.Name)
		}
		return names
	}
	verifier := func() string {
		var gw appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-tool-gateway"), &gw)).To(Succeed())
		value, _ := envValue(gw.Spec.Template.Spec.Containers[0].Env, "SKQUAD_TOOL_GATEWAY_BOUNDARY_VERIFIER")
		return value
	}
	create := func(mode platformv1alpha1.NetworkPolicyMode) {
		p := validPlatform(name)
		p.Spec.Profile = platformv1alpha1.ProfileMinimal
		p.Spec.NetworkPolicy = mode
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
	}

	BeforeEach(func() {
		recorder = events.NewFakeRecorder(10)
		verdict = toolplane.Enforced
	})
	AfterEach(func() { deletePlatform(ctx, key) })

	It("keeps the policies while the gateway has no answer yet", func() {
		create("")
		verdict = toolplane.Unproven
		toToolPlane()
		Expect(enforced()).To(BeNil())
		Expect(policies()).NotTo(BeEmpty())
		Expect(verifier()).To(Equal("probe"))
	})

	It("asks again when Auto replaces Disabled", func() {
		create(platformv1alpha1.NetworkPolicyDisabled)
		toToolPlane()
		Expect(verifier()).To(Equal("static"))

		verdict = toolplane.Unproven
		p := get()
		p.Spec.NetworkPolicy = platformv1alpha1.NetworkPolicyAuto
		Expect(k8sClient.Update(ctx, p)).To(Succeed())
		reconcileIt()
		Expect(enforced()).To(BeNil())
		Expect(verifier()).To(Equal("probe"))
		Expect(policies()).NotTo(BeEmpty())
	})

	It("installs without policies and warns when they have no effect", func() {
		create("")
		verdict = toolplane.Unproven
		toToolPlane()
		Expect(policies()).NotTo(BeEmpty())
		verdict = toolplane.NotEnforced
		reconcileIt()

		Expect(policies()).To(BeEmpty())
		Expect(verifier()).To(Equal("static"))
		err := k8sClient.Get(ctx, named(name+"-fence-canary"), &appsv1.Deployment{})
		Expect(errors.IsNotFound(err)).To(BeTrue())
		Expect(enforced().Status).To(Equal(metav1.ConditionFalse))
		Expect(recorder.Events).To(Receive(ContainSubstring("NoNetworkIsolation")))

		markDeploymentReady(ctx, name+"-tool-gateway")
		reconcileIt()
		markDeploymentReady(ctx, name+"-web")
		reconcileIt()
		var op appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-operator"), &op)).To(Succeed())
		value, _ := envValue(op.Spec.Template.Spec.Containers[0].Env, "SKQUAD_NETPOL_GUARD_ENABLED")
		Expect(value).To(Equal("false"))
		Expect(recorder.Events).NotTo(Receive())

		markDeploymentReady(ctx, name+"-operator")
		reconcileIt()
		Expect(get().Status.Phase).To(Equal(platformv1alpha1.PhaseReady))
	})

	It("never drops the policies once the check has passed", func() {
		create("")
		toToolPlane()
		Expect(policies()).NotTo(BeEmpty())

		verdict = toolplane.NotEnforced
		p := get()
		p.Spec.Version = "0.2.756"
		Expect(k8sClient.Update(ctx, p)).To(Succeed())
		reconcileIt()
		Expect(enforced().Status).To(Equal(metav1.ConditionTrue))
		Expect(policies()).NotTo(BeEmpty())
	})

	It("creates the policies again when Required replaces a failed check", func() {
		create("")
		verdict = toolplane.NotEnforced
		toToolPlane()
		Expect(policies()).To(BeEmpty())

		p := get()
		p.Spec.NetworkPolicy = platformv1alpha1.NetworkPolicyRequired
		Expect(k8sClient.Update(ctx, p)).To(Succeed())
		reconcileIt()
		Expect(policies()).NotTo(BeEmpty())
		Expect(verifier()).To(Equal("probe"))
	})

	It("removes the policies when Disabled", func() {
		create("")
		toToolPlane()
		Expect(policies()).NotTo(BeEmpty())

		p := get()
		p.Spec.NetworkPolicy = platformv1alpha1.NetworkPolicyDisabled
		Expect(k8sClient.Update(ctx, p)).To(Succeed())
		reconcileIt()
		Expect(policies()).To(BeEmpty())
		Expect(enforced().Reason).To(Equal(reasonDisabled))
	})
})
