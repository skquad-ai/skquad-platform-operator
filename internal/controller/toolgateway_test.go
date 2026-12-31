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
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/toolplane"
)

// markDeploymentReady fakes what a kubelet would do, so a phase gated on a
// Deployment can be driven forward under envtest.
func markDeploymentReady(ctx context.Context, name string) {
	GinkgoHelper()
	var dep appsv1.Deployment
	key := types.NamespacedName{Name: name, Namespace: "default"}
	Expect(k8sClient.Get(ctx, key, &dep)).To(Succeed())
	want := int32(1)
	if dep.Spec.Replicas != nil {
		want = *dep.Spec.Replicas
	}
	dep.Status.Replicas = want
	dep.Status.ReadyReplicas = want
	dep.Status.UpdatedReplicas = want
	dep.Status.ObservedGeneration = dep.Generation
	Expect(k8sClient.Status().Update(ctx, &dep)).To(Succeed())
}

var _ = Describe("Tool plane", func() {
	ctx := context.Background()

	Context("Once the control plane is ready", func() {
		const name = "tp"
		ns := "default"

		key := types.NamespacedName{Name: name, Namespace: ns}
		gwName := name + "-tool-gateway"
		canaryName := name + "-fence-canary"

		named := func(n string) types.NamespacedName {
			return types.NamespacedName{Name: n, Namespace: ns}
		}

		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, validPlatform(name))).To(Succeed())
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markPostgresReady(ctx, name)
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markDeploymentReady(ctx, name+"-api-server")
			markDeploymentReady(ctx, name+"-llm-gateway")
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			deletePlatform(ctx, key)
			for _, n := range []string{name + "-postgres", name + "-llm-gateway", gwName} {
				_ = k8sClient.Delete(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: ns},
				})
			}
		})

		It("fences the gateway off the cluster's own address ranges", func() {
			var policy networkingv1.NetworkPolicy
			Expect(k8sClient.Get(ctx, named(gwName+"-egress"), &policy)).To(Succeed())

			var public *networkingv1.IPBlock
			for _, rule := range policy.Spec.Egress {
				for _, peer := range rule.To {
					if peer.IPBlock != nil && peer.IPBlock.CIDR == "0.0.0.0/0" {
						public = peer.IPBlock
					}
				}
			}
			Expect(public).NotTo(BeNil(), "the gateway needs internet egress")
			// This carve-out is the fence. Without it the blanket allow
			// reaches every pod and Service in the cluster.
			Expect(public.Except).To(ConsistOf("10.42.0.0/16", "10.43.0.0/16"))
		})

		It("carries a custom cluster CIDR through to the fence", func() {
			var p platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
			p.Spec.Components.ToolGateway.ClusterCIDRs = []string{"192.168.0.0/16"}
			Expect(k8sClient.Update(ctx, &p)).To(Succeed())

			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var policy networkingv1.NetworkPolicy
			Expect(k8sClient.Get(ctx, named(gwName+"-egress"), &policy)).To(Succeed())
			for _, rule := range policy.Spec.Egress {
				for _, peer := range rule.To {
					if peer.IPBlock != nil && peer.IPBlock.CIDR == "0.0.0.0/0" {
						Expect(peer.IPBlock.Except).To(ConsistOf("192.168.0.0/16"))
					}
				}
			}
		})

		It("gives the gateway a token the Kubernetes API will not accept", func() {
			var dep appsv1.Deployment
			Expect(k8sClient.Get(ctx, named(gwName), &dep)).To(Succeed())

			// A token minted for the kube-apiserver's own audience would
			// also work against the Kubernetes API. This one is scoped to
			// the control plane's internal listener and nothing else.
			var projected *corev1.ServiceAccountTokenProjection
			for _, v := range dep.Spec.Template.Spec.Volumes {
				if v.Projected == nil {
					continue
				}
				for _, s := range v.Projected.Sources {
					if s.ServiceAccountToken != nil {
						projected = s.ServiceAccountToken
					}
				}
			}
			Expect(projected).NotTo(BeNil())
			Expect(projected.Audience).To(Equal(name + "-api-server.default.svc/internal"))

			// It must not get an ordinary API token as well.
			Expect(dep.Spec.Template.Spec.AutomountServiceAccountToken).To(Equal(ptr.To(false)))
		})

		It("tells the api-server which ServiceAccount may act as the gateway", func() {
			var api appsv1.Deployment
			Expect(k8sClient.Get(ctx, named(name+"-api-server"), &api)).To(Succeed())

			value, ok := envValue(api.Spec.Template.Spec.Containers[0].Env, "SKQUAD_INTERNAL_WORKLOAD_ROLES")
			Expect(ok).To(BeTrue())
			// An exact username. A wildcard here would let any
			// ServiceAccount in the namespace act as the gateway.
			Expect(value).To(Equal("system:serviceaccount:default:" + gwName + "=gateway"))
			Expect(value).NotTo(ContainSubstring("*"))
		})

		It("points the probe at both canary ports as host:port", func() {
			var dep appsv1.Deployment
			Expect(k8sClient.Get(ctx, named(gwName), &dep)).To(Succeed())

			value, ok := envValue(dep.Spec.Template.Spec.Containers[0].Env,
				"SKQUAD_TOOL_GATEWAY_BOUNDARY_CANARY")
			Expect(ok).To(BeTrue())
			// The gateway parses this strictly and exits on a bare
			// hostname. Both ports are probed: the fence must close 80 and
			// 443, and confirming only one would miss half of it.
			Expect(value).To(Equal(canaryName + ".default.svc:80," + canaryName + ".default.svc:443"))
		})

		It("keeps the canary Service headless", func() {
			var svc corev1.Service
			Expect(k8sClient.Get(ctx, named(canaryName), &svc)).To(Succeed())
			// A ClusterIP would bring kube-proxy into the path, and its
			// REJECT could look exactly like a working fence.
			Expect(svc.Spec.ClusterIP).To(Equal(corev1.ClusterIPNone))
			Expect(svc.Spec.PublishNotReadyAddresses).To(BeFalse())
			Expect(svc.Spec.Ports).To(HaveLen(2))
		})

		It("lets anything reach the canary, so only the fence can block it", func() {
			var policy networkingv1.NetworkPolicy
			Expect(k8sClient.Get(ctx, named(canaryName+"-ingress"), &policy)).To(Succeed())
			Expect(policy.Spec.PolicyTypes).To(ConsistOf(networkingv1.PolicyTypeIngress))
			// An ingress rule with no peers allows every source. If a
			// default-deny ingress policy blocked the canary instead, the
			// probe would read "blocked" with no fence in place at all.
			Expect(policy.Spec.Ingress).To(HaveLen(1))
			Expect(policy.Spec.Ingress[0].From).To(BeEmpty())
		})

		It("drains the canary for longer than it waits to be killed", func() {
			var dep appsv1.Deployment
			Expect(k8sClient.Get(ctx, named(canaryName), &dep)).To(Succeed())

			grace := dep.Spec.Template.Spec.TerminationGracePeriodSeconds
			Expect(grace).NotTo(BeNil())
			// A canary killed before it finishes draining looks blocked,
			// which reports a fence that may not exist.
			Expect(*grace).To(BeNumerically(">", int64(15)))

			value, ok := envValue(dep.Spec.Template.Spec.Containers[0].Env, "SKQUAD_FENCE_CANARY_DRAIN")
			Expect(ok).To(BeTrue())
			Expect(value).To(Equal("15s"))
		})

		It("brings up a replacement canary before retiring the old one", func() {
			var dep appsv1.Deployment
			Expect(k8sClient.Get(ctx, named(canaryName), &dep)).To(Succeed())
			// With no canary resolving, the probe is inconclusive and the
			// gateway goes NotReady, so a rollout must never leave a gap.
			Expect(dep.Spec.Strategy.RollingUpdate).NotTo(BeNil())
			Expect(dep.Spec.Strategy.RollingUpdate.MaxUnavailable.IntValue()).To(Equal(0))
		})

		It("holds at the tool plane until the gateway proves its fence", func() {
			var stored platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
			// The gateway's own readiness probe fails until the boundary
			// verifier confirms the fence, so Deployment readiness already
			// means the canary passed. The operator adds no check of its
			// own; it just refuses to move on.
			Expect(stored.Status.Phase).To(Equal(platformv1alpha1.PhaseToolPlane))
			Expect(stored.Status.ComponentsReady).To(Equal("3/5"))
		})
	})

	Context("When the canary runs but the gateway stays unready", func() {
		const name = "tp-fence"

		key := types.NamespacedName{Name: name, Namespace: "default"}

		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, validPlatform(name))).To(Succeed())
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markPostgresReady(ctx, name)
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markDeploymentReady(ctx, name+"-api-server")
			markDeploymentReady(ctx, name+"-llm-gateway")
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			deletePlatform(ctx, key)
			for _, n := range []string{name + "-postgres", name + "-llm-gateway", name + "-tool-gateway"} {
				_ = k8sClient.Delete(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
				})
			}
		})

		It("says the fence is not enforced when only the gateway is stuck", func() {
			old := toolplane.CanaryPatience
			toolplane.CanaryPatience = 0
			defer func() { toolplane.CanaryPatience = old }()

			markDeploymentReady(ctx, name+"-fence-canary")
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var p platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
			degraded := meta.FindStatusCondition(p.Status.Conditions, platformv1alpha1.ConditionDegraded)
			Expect(degraded).NotTo(BeNil())
			Expect(degraded.Status).To(Equal(metav1.ConditionTrue))
			Expect(degraded.Reason).To(Equal("EgressFenceNotEnforced"))
			Expect(degraded.Message).To(ContainSubstring("clusterCIDRs"))
		})
	})

	Context("When the canary cannot pass", func() {
		const name = "tp-canary"

		key := types.NamespacedName{Name: name, Namespace: "default"}

		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, validPlatform(name))).To(Succeed())
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markPostgresReady(ctx, name)
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markDeploymentReady(ctx, name+"-api-server")
			markDeploymentReady(ctx, name+"-llm-gateway")
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			deletePlatform(ctx, key)
			for _, n := range []string{name + "-postgres", name + "-llm-gateway", name + "-tool-gateway"} {
				_ = k8sClient.Delete(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
				})
			}
		})

		It("names the range when the canary pod is outside clusterCIDRs", func() {
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      name + "-fence-canary-outside",
					Namespace: "default",
					Labels: map[string]string{
						"app.kubernetes.io/name":      "skquad",
						"app.kubernetes.io/instance":  name,
						"app.kubernetes.io/component": "fence-canary",
					},
				},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "canary", Image: "canary"}}},
			}
			Expect(k8sClient.Create(ctx, pod)).To(Succeed())
			defer func() {
				_ = k8sClient.Delete(ctx, pod, client.GracePeriodSeconds(0))
			}()
			pod.Status.PodIP = "10.244.0.12"
			pod.Status.PodIPs = []corev1.PodIP{{IP: "10.244.0.12"}}
			Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())

			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var p platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
			degraded := meta.FindStatusCondition(p.Status.Conditions, platformv1alpha1.ConditionDegraded)
			Expect(degraded).NotTo(BeNil())
			Expect(degraded.Status).To(Equal(metav1.ConditionTrue))
			Expect(degraded.Reason).To(Equal("ClusterCIDRsMismatch"))
			Expect(degraded.Message).To(ContainSubstring("10.244.0.12"))
			Expect(degraded.Message).To(ContainSubstring("clusterCIDRs"))

			p.Spec.Components.ToolGateway.ClusterCIDRs = []string{"10.244.0.0/16", "10.96.0.0/12"}
			Expect(k8sClient.Update(ctx, &p)).To(Succeed())
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
			degraded = meta.FindStatusCondition(p.Status.Conditions, platformv1alpha1.ConditionDegraded)
			Expect(degraded.Status).To(Equal(metav1.ConditionFalse))
		})

		It("stays patient while the canary is young", func() {
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var p platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
			Expect(p.Status.Phase).To(Equal(platformv1alpha1.PhaseToolPlane))
			degraded := meta.FindStatusCondition(p.Status.Conditions, platformv1alpha1.ConditionDegraded)
			Expect(degraded).NotTo(BeNil())
			Expect(degraded.Status).To(Equal(metav1.ConditionFalse))
			Expect(degraded.Message).To(ContainSubstring("waiting for fence-canary, tool-gateway"))
		})

		It("names the likely cause once the canary has had its chance", func() {
			old := toolplane.CanaryPatience
			toolplane.CanaryPatience = 0
			defer func() { toolplane.CanaryPatience = old }()

			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var p platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
			Expect(p.Status.Phase).To(Equal(platformv1alpha1.PhaseToolPlane))
			degraded := meta.FindStatusCondition(p.Status.Conditions, platformv1alpha1.ConditionDegraded)
			Expect(degraded).NotTo(BeNil())
			Expect(degraded.Status).To(Equal(metav1.ConditionTrue))
			Expect(degraded.Reason).To(Equal("FenceCanaryNotPassing"))
			Expect(degraded.Message).To(ContainSubstring("NetworkPolicy"))

			markDeploymentReady(ctx, name+"-tool-gateway")
			markDeploymentReady(ctx, name+"-fence-canary")
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
			degraded = meta.FindStatusCondition(p.Status.Conditions, platformv1alpha1.ConditionDegraded)
			Expect(degraded.Status).To(Equal(metav1.ConditionFalse))
		})
	})

	Context("At the minimal profile", func() {
		const name = "tp-min"

		key := types.NamespacedName{Name: name, Namespace: "default"}

		named := func(n string) types.NamespacedName {
			return types.NamespacedName{Name: n, Namespace: "default"}
		}

		march := func() {
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markPostgresReady(ctx, name)
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markDeploymentReady(ctx, name+"-api-server")
			markDeploymentReady(ctx, name+"-llm-gateway")
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
		}

		AfterEach(func() {
			deletePlatform(ctx, key)
			for _, n := range []string{name + "-postgres", name + "-llm-gateway", name + "-tool-gateway"} {
				_ = k8sClient.Delete(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
				})
			}
		})

		It("skips a switched-off tool plane and still brings the console", func() {
			p := validPlatform(name)
			p.Spec.Profile = platformv1alpha1.ProfileMinimal
			p.Spec.Components.ToolGateway.Enabled = ptr.To(false)
			Expect(k8sClient.Create(ctx, p)).To(Succeed())
			march()

			var web appsv1.Deployment
			Expect(k8sClient.Get(ctx, named(name+"-web"), &web)).To(Succeed())
			err := k8sClient.Get(ctx, named(name+"-tool-gateway"), &appsv1.Deployment{})
			Expect(errors.IsNotFound(err)).To(BeTrue())

			var api appsv1.Deployment
			Expect(k8sClient.Get(ctx, named(name+"-api-server"), &api)).To(Succeed())
			_, hasURL := envValue(api.Spec.Template.Spec.Containers[0].Env, "SKQUAD_TOOL_GATEWAY_URL")
			Expect(hasURL).To(BeFalse())
		})

		It("tears the tool plane down when it is switched off", func() {
			Expect(k8sClient.Create(ctx, validPlatform(name))).To(Succeed())
			march()

			var gw appsv1.Deployment
			Expect(k8sClient.Get(ctx, named(name+"-tool-gateway"), &gw)).To(Succeed())

			var p platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &p)).To(Succeed())
			p.Spec.Components.ToolGateway.Enabled = ptr.To(false)
			Expect(k8sClient.Update(ctx, &p)).To(Succeed())
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markDeploymentReady(ctx, name+"-api-server")
			markDeploymentReady(ctx, name+"-llm-gateway")
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			for _, n := range []string{name + "-tool-gateway", name + "-fence-canary"} {
				err := k8sClient.Get(ctx, named(n), &appsv1.Deployment{})
				Expect(errors.IsNotFound(err)).To(BeTrue(), n)
			}
			for _, n := range []string{name + "-tool-gateway-ingress", name + "-tool-gateway-egress", name + "-fence-canary-ingress"} {
				err := k8sClient.Get(ctx, named(n), &networkingv1.NetworkPolicy{})
				Expect(errors.IsNotFound(err)).To(BeTrue(), n)
			}
		})
	})

	Context("Before the control plane is ready", func() {
		const name = "tp-order"

		key := types.NamespacedName{Name: name, Namespace: "default"}

		AfterEach(func() {
			deletePlatform(ctx, key)
			for _, n := range []string{name + "-postgres", name + "-llm-gateway"} {
				_ = k8sClient.Delete(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
				})
			}
		})

		It("creates no gateway that would fail its own launch gate", func() {
			Expect(k8sClient.Create(ctx, validPlatform(name))).To(Succeed())
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markPostgresReady(ctx, name)
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			// The gateway's readiness gate needs the control plane's policy
			// path reachable. Starting it earlier only produces 503s.
			var dep appsv1.Deployment
			err = k8sClient.Get(ctx, types.NamespacedName{
				Name: name + "-tool-gateway", Namespace: "default",
			}, &dep)
			Expect(errors.IsNotFound(err)).To(BeTrue())
		})
	})
})
