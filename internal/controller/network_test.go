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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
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
	var now time.Time
	var r *SkquadPlatformReconciler
	reconcileIt := func() {
		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())
	}
	reconcileFor := func(d time.Duration) {
		for end := now.Add(d); now.Before(end); {
			now = now.Add(10 * time.Second)
			reconcileIt()
		}
	}
	setMode := func(mode platformv1alpha1.NetworkPolicyMode) {
		var p platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
		p.Spec.NetworkPolicy = mode
		Expect(k8sClient.Update(ctx, &p)).To(Succeed())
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
		now = time.Now()
		r = &SkquadPlatformReconciler{
			Client: k8sClient, Scheme: k8sClient.Scheme(), Recorder: recorder, Now: func() time.Time { return now },
			FenceVerdict: func(context.Context, *platformv1alpha1.SkquadPlatform) (toolplane.Verdict, error) {
				return verdict, nil
			},
		}
	})
	AfterEach(func() { deletePlatform(ctx, key) })

	pastReports := func(names ...string) {
		p := get()
		p.Status.Conditions = nil
		p.Status.Phase = platformv1alpha1.PhaseReady
		p.Status.Components = nil
		for _, n := range names {
			p.Status.Components = append(p.Status.Components, platformv1alpha1.ComponentState{Name: n, Ready: true})
		}
		Expect(k8sClient.Status().Update(ctx, p)).To(Succeed())
	}

	It("requires isolation by default", func() {
		create("")
		Expect(get().Spec.NetworkPolicy).To(Equal(platformv1alpha1.NetworkPolicyRequired))
		verdict = toolplane.NotBlocked
		toToolPlane()
		reconcileFor(10 * time.Minute)
		Expect(enforced().Status).To(Equal(metav1.ConditionUnknown))
		Expect(enforced().Message).To(ContainSubstring("set spec.networkPolicy to Auto"))
		Expect(verifier()).To(Equal("probe"))
		Expect(policies()).NotTo(BeEmpty())
	})

	It("keeps waiting while the gateway has no answer yet", func() {
		create(platformv1alpha1.NetworkPolicyAuto)
		verdict = toolplane.Unproven
		toToolPlane()
		reconcileFor(10 * time.Minute)
		Expect(enforced().Status).To(Equal(metav1.ConditionUnknown))
		Expect(verifier()).To(Equal("probe"))
	})

	It("asks again when Auto replaces Disabled", func() {
		create(platformv1alpha1.NetworkPolicyDisabled)
		toToolPlane()
		Expect(verifier()).To(Equal("static"))
		Expect(policies()).To(BeEmpty())

		verdict = toolplane.Unproven
		setMode(platformv1alpha1.NetworkPolicyAuto)
		reconcileIt()
		Expect(enforced().Status).To(Equal(metav1.ConditionUnknown))
		Expect(verifier()).To(Equal("probe"))
		Expect(policies()).NotTo(BeEmpty())
	})

	It("stops waiting, warns and keeps the policies when they have no effect", func() {
		create(platformv1alpha1.NetworkPolicyAuto)
		verdict = toolplane.NotBlocked
		toToolPlane()
		before := policies()
		reconcileFor(2 * time.Minute)
		Expect(enforced().Status).To(Equal(metav1.ConditionUnknown))
		Expect(verifier()).To(Equal("probe"))

		reconcileFor(2 * time.Minute)
		Expect(enforced().Status).To(Equal(metav1.ConditionFalse))
		Expect(verifier()).To(Equal("static"))
		Expect(policies()).To(ContainElements(name+"-tool-gateway-egress", name+"-tool-gateway-ingress"))
		Expect(before).To(ContainElements(name+"-tool-gateway-egress", name+"-tool-gateway-ingress"))
		err := k8sClient.Get(ctx, named(name+"-fence-canary"), &appsv1.Deployment{})
		Expect(errors.IsNotFound(err)).To(BeTrue())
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

	It("starts counting again after any other answer", func() {
		create(platformv1alpha1.NetworkPolicyAuto)
		verdict = toolplane.NotBlocked
		toToolPlane()
		reconcileFor(2 * time.Minute)
		verdict = toolplane.Unproven
		reconcileFor(10 * time.Second)
		verdict = toolplane.NotBlocked
		reconcileFor(2 * time.Minute)
		Expect(enforced().Status).To(Equal(metav1.ConditionUnknown))
	})

	It("does not count answers from long ago", func() {
		create(platformv1alpha1.NetworkPolicyAuto)
		verdict = toolplane.NotBlocked
		toToolPlane()
		reconcileFor(2 * time.Minute)
		now = now.Add(time.Hour)
		reconcileIt()
		Expect(enforced().Status).To(Equal(metav1.ConditionUnknown))
	})

	It("never gives up isolation once the check has passed", func() {
		create("")
		toToolPlane()
		Expect(enforced().Status).To(Equal(metav1.ConditionTrue))

		verdict = toolplane.NotBlocked
		setMode(platformv1alpha1.NetworkPolicyAuto)
		reconcileFor(10 * time.Minute)
		Expect(enforced().Status).To(Equal(metav1.ConditionTrue))
		Expect(verifier()).To(Equal("probe"))
	})

	It("trusts the fence an older operator already required", func() {
		create(platformv1alpha1.NetworkPolicyAuto)
		toToolPlane()
		pastReports("postgres", "fence-canary", "tool-gateway", "operator")
		verdict = toolplane.NotBlocked
		reconcileFor(10 * time.Minute)
		Expect(enforced().Status).To(Equal(metav1.ConditionTrue))
		Expect(verifier()).To(Equal("probe"))
	})

	DescribeTable("does not trust an older operator whose fence never passed",
		func(canaryReady, gatewayReady bool) {
			create("")
			toToolPlane()
			p := get()
			p.Status.Conditions = nil
			p.Status.Phase = platformv1alpha1.PhaseToolPlane
			p.Status.Components = []platformv1alpha1.ComponentState{
				{Name: "fence-canary", Ready: canaryReady}, {Name: "tool-gateway", Ready: gatewayReady},
			}
			Expect(k8sClient.Status().Update(ctx, p)).To(Succeed())
			verdict = toolplane.NotBlocked
			reconcileFor(10 * time.Minute)
			Expect(enforced().Status).To(Equal(metav1.ConditionUnknown))
			Expect(enforced().Message).To(ContainSubstring("set spec.networkPolicy to Auto"))

			setMode(platformv1alpha1.NetworkPolicyAuto)
			reconcileIt()
			Expect(enforced().Status).To(Equal(metav1.ConditionFalse))
			Expect(verifier()).To(Equal("static"))
		},
		Entry("neither is ready", false, false),
		Entry("only the canary is ready", true, false),
		Entry("only the gateway is ready", false, true),
	)

	It("leaves an older minimal platform without a tool gateway", func() {
		create("")
		pastReports("postgres", "web", "operator")
		toToolPlane()
		Expect(meta.IsStatusConditionTrue(get().Status.Conditions, platformv1alpha1.ConditionToolGatewayLeftOut)).To(BeTrue())
		err := k8sClient.Get(ctx, named(name+"-tool-gateway"), &appsv1.Deployment{})
		Expect(errors.IsNotFound(err)).To(BeTrue())

		p := get()
		p.Spec.Components.ToolGateway.Enabled = ptr.To(true)
		Expect(k8sClient.Update(ctx, p)).To(Succeed())
		reconcileIt()
		markDeploymentReady(ctx, name+"-api-server")
		reconcileIt()
		Expect(verifier()).To(Equal("probe"))
	})

	It("waits again when Required replaces a failed check", func() {
		create(platformv1alpha1.NetworkPolicyAuto)
		verdict = toolplane.NotBlocked
		toToolPlane()
		reconcileFor(4 * time.Minute)
		Expect(verifier()).To(Equal("static"))

		setMode(platformv1alpha1.NetworkPolicyRequired)
		reconcileIt()
		Expect(verifier()).To(Equal("probe"))
		Expect(enforced().Status).To(Equal(metav1.ConditionUnknown))
	})

	It("removes the policies when Disabled", func() {
		create("")
		toToolPlane()
		Expect(policies()).NotTo(BeEmpty())

		setMode(platformv1alpha1.NetworkPolicyDisabled)
		reconcileIt()
		Expect(policies()).To(BeEmpty())
		Expect(enforced().Reason).To(Equal(reasonDisabled))
	})
})
