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
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/browserservice"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/skquadoperator"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

func markDeploymentReadyAt(ctx context.Context, namespace, name string) {
	GinkgoHelper()
	var dep appsv1.Deployment
	key := types.NamespacedName{Name: name, Namespace: namespace}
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

var _ = Describe("The quarantined extras", Ordered, func() {
	ctx := context.Background()

	const ns = "quar"
	const name = "q1"
	key := types.NamespacedName{Name: name, Namespace: ns}

	browserNS := ns + "-browser"
	egressNS := ns + "-egress"
	terminalNS := ns + "-terminal"

	at := func(namespace, n string) types.NamespacedName {
		return types.NamespacedName{Name: n, Namespace: namespace}
	}

	reconcileAgain := func() {
		GinkgoHelper()
		_, err := reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
	}

	BeforeAll(func() {
		Expect(k8sClient.Create(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: ns},
		})).To(Succeed())

		p := validPlatform(name)
		p.Namespace = ns
		p.Spec.Components.AgentEgress.SpoofDrillPassedOn = "2026-12-21"
		p.Spec.Components.TerminalService.Recording.Endpoint = "http://minio.minio.svc.cluster.local:9000"
		p.Spec.Components.K8sMcp.Namespaces = []string{ns}
		p.Spec.Components.K8sMcp.ArgoCDApps = []string{"demo-app"}
		p.Spec.Components.K8sMcp.ArgoCDNamespace = ns
		Expect(k8sClient.Create(ctx, p)).To(Succeed())

		reconcileAgain()
		var sts appsv1.StatefulSet
		Expect(k8sClient.Get(ctx, at(ns, name+"-postgres"), &sts)).To(Succeed())
		sts.Status.Replicas = 1
		sts.Status.ReadyReplicas = 1
		sts.Status.ObservedGeneration = sts.Generation
		Expect(k8sClient.Status().Update(ctx, &sts)).To(Succeed())

		reconcileAgain()
		markDeploymentReadyAt(ctx, ns, name+"-api-server")
		markDeploymentReadyAt(ctx, ns, name+"-llm-gateway")
		reconcileAgain()
		markDeploymentReadyAt(ctx, ns, name+"-tool-gateway")
		markDeploymentReadyAt(ctx, ns, name+"-fence-canary")
		reconcileAgain()
		markDeploymentReadyAt(ctx, ns, name+"-web")
		markDeploymentReadyAt(ctx, ns, name+"-embedder")
		reconcileAgain()
		markDeploymentReadyAt(ctx, ns, name+"-operator")
		markDeploymentReadyAt(ctx, egressNS, name+"-http-proxy")
		markDeploymentReadyAt(ctx, browserNS, name+"-browser-service")
		markDeploymentReadyAt(ctx, terminalNS, name+"-step-ca")
		markDeploymentReadyAt(ctx, terminalNS, name+"-terminal-service")
		markDeploymentReadyAt(ctx, ns, name+"-k8s-mcp")
		reconcileAgain()
	})

	AfterAll(func() {
		deletePlatform(ctx, key)
	})

	It("reaches Ready with every extra counted", func() {
		var stored platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
		Expect(stored.Status.Phase).To(Equal(platformv1alpha1.PhaseReady))
		Expect(stored.Status.ComponentsReady).To(Equal("12/12"))
	})

	It("quarantines each namespace under the restricted pod-security profile", func() {
		for _, n := range []string{browserNS, egressNS, terminalNS} {
			var namespace corev1.Namespace
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: n}, &namespace)).To(Succeed())
			Expect(namespace.Labels["pod-security.kubernetes.io/enforce"]).To(Equal("restricted"), n)
			Expect(namespace.Labels["app.kubernetes.io/managed-by"]).To(Equal("skquad-platform-operator"), n)
		}
	})

	It("lets the browser out only through the proxy", func() {
		var dep appsv1.Deployment
		Expect(k8sClient.Get(ctx, at(browserNS, name+"-browser-service"), &dep)).To(Succeed())
		Expect(dep.Spec.Template.Labels[browserservice.EgressLabel]).To(Equal("proxy"))
		Expect(*dep.Spec.Template.Spec.AutomountServiceAccountToken).To(BeFalse())
		proxyURL, ok := envValue(dep.Spec.Template.Spec.Containers[0].Env, "BROWSER_PROXY")
		Expect(ok).To(BeTrue())
		Expect(proxyURL).To(Equal("http://" + name + "-http-proxy." + egressNS + ".svc.cluster.local:8888"))

		var egress networkingv1.NetworkPolicy
		Expect(k8sClient.Get(ctx, at(browserNS, name+"-browser-service-egress-via-proxy"), &egress)).To(Succeed())
		Expect(egress.Spec.PodSelector.MatchLabels[browserservice.EgressLabel]).To(Equal("proxy"))

		var deny networkingv1.NetworkPolicy
		Expect(k8sClient.Get(ctx, at(browserNS, name+"-browser-service-default-deny"), &deny)).To(Succeed())
	})

	It("mirrors the browser token and parks a custody copy for the gateway", func() {
		var home, mirror, custody corev1.Secret
		Expect(k8sClient.Get(ctx, at(ns, name+"-browser-service-internal-token"), &home)).To(Succeed())
		Expect(k8sClient.Get(ctx, at(browserNS, name+"-browser-service-internal-token"), &mirror)).To(Succeed())
		Expect(k8sClient.Get(ctx, at(ns, platform.BrowserMcpCustodySecretName), &custody)).To(Succeed())
		Expect(home.Data["token"]).NotTo(BeEmpty())
		Expect(mirror.Data["token"]).To(Equal(home.Data["token"]))
		Expect(custody.Data["token"]).To(Equal(home.Data["token"]))
	})

	It("scales the proxy by autoscaler, not by replicas", func() {
		var hpa autoscalingv2.HorizontalPodAutoscaler
		Expect(k8sClient.Get(ctx, at(egressNS, name+"-http-proxy"), &hpa)).To(Succeed())
		Expect(*hpa.Spec.MinReplicas).To(Equal(int32(2)))

		var dep appsv1.Deployment
		Expect(k8sClient.Get(ctx, at(egressNS, name+"-http-proxy"), &dep)).To(Succeed())
		callerRules, ok := envValue(dep.Spec.Template.Spec.Containers[0].Env, "CALLER_RULES")
		Expect(ok).To(BeTrue())
		Expect(callerRules).To(Equal("on"))
		Expect(*dep.Spec.Template.Spec.AutomountServiceAccountToken).To(BeTrue())
	})

	It("grants the proxy its caller lookups once the drill is recorded", func() {
		callers := egressNS + ":" + name + "-http-proxy-callers"
		var role rbacv1.ClusterRole
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: callers}, &role)).To(Succeed())
		var binding rbacv1.ClusterRoleBinding
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: callers}, &binding)).To(Succeed())
	})

	It("seeds the terminal with its CA secrets and an empty recording secret", func() {
		var passwords corev1.Secret
		Expect(k8sClient.Get(ctx, at(terminalNS, name+"-step-ca-passwords"), &passwords)).To(Succeed())
		Expect(passwords.Data["ca-password.txt"]).NotTo(BeEmpty())
		Expect(passwords.Data["provisioner-password.txt"]).NotTo(BeEmpty())

		var recording corev1.Secret
		Expect(k8sClient.Get(ctx, at(terminalNS, name+"-terminal-service-recording"), &recording)).To(Succeed())
		Expect(recording.Data["access-key"]).To(BeEmpty())

		var pvc corev1.PersistentVolumeClaim
		Expect(k8sClient.Get(ctx, at(terminalNS, name+"-step-ca-data"), &pvc)).To(Succeed())
	})

	It("points the gateway at the browser and terminal", func() {
		var dep appsv1.Deployment
		Expect(k8sClient.Get(ctx, at(ns, name+"-tool-gateway"), &dep)).To(Succeed())
		env := dep.Spec.Template.Spec.Containers[0].Env
		_, ok := envValue(env, "SKQUAD_BROWSER_INTERNAL_TOKEN")
		Expect(ok).To(BeTrue())
		terminalURL, ok := envValue(env, "SKQUAD_TERMINAL_SERVICE_URL")
		Expect(ok).To(BeTrue())
		Expect(terminalURL).To(Equal("http://" + name + "-terminal-service." + terminalNS + ".svc.cluster.local:8091"))
		_, ok = envValue(env, "SKQUAD_TERMINAL_INTERNAL_TOKEN")
		Expect(ok).To(BeTrue())
	})

	It("tells the api server that egress is in force", func() {
		var dep appsv1.Deployment
		Expect(k8sClient.Get(ctx, at(ns, name+"-api-server"), &dep)).To(Succeed())
		egress, ok := envValue(dep.Spec.Template.Spec.Containers[0].Env, "SKQUAD_AGENT_EGRESS_ENABLED")
		Expect(ok).To(BeTrue())
		Expect(egress).To(Equal("true"))
	})

	It("hands the skquad operator its browser and egress settings", func() {
		var dep appsv1.Deployment
		Expect(k8sClient.Get(ctx, at(ns, name+"-operator"), &dep)).To(Succeed())
		env := dep.Spec.Template.Spec.Containers[0].Env
		browserNSEnv, ok := envValue(env, "SKQUAD_BROWSER_NAMESPACE")
		Expect(ok).To(BeTrue())
		Expect(browserNSEnv).To(Equal(browserNS))
		_, ok = envValue(env, "SKQUAD_AGENT_EGRESS_PROXY_URL")
		Expect(ok).To(BeTrue())
		labelsEnv, ok := envValue(env, "SKQUAD_AGENT_EGRESS_PROXY_POD_LABELS")
		Expect(ok).To(BeTrue())
		Expect(labelsEnv).To(ContainSubstring(`"app.kubernetes.io/component":"http-proxy"`))

		var role rbacv1.ClusterRole
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ns + ":" + name + "-operator"}, &role)).To(Succeed())
		var bindable []string
		for _, rule := range role.Rules {
			for _, verb := range rule.Verbs {
				if verb == "bind" {
					bindable = rule.ResourceNames
				}
			}
		}
		Expect(bindable).To(ConsistOf(skquadoperator.AgentWorkspaceExecRole, name+"-operator-squad-browser"))
	})

	It("scopes k8s-mcp by RBAC pinned to the allowlist", func() {
		var reader rbacv1.Role
		Expect(k8sClient.Get(ctx, at(ns, name+"-k8s-mcp-reader"), &reader)).To(Succeed())

		var argo rbacv1.Role
		Expect(k8sClient.Get(ctx, at(ns, name+"-k8s-mcp-argocd"), &argo)).To(Succeed())
		var pinned []string
		for _, rule := range argo.Rules {
			if len(rule.ResourceNames) > 0 {
				pinned = rule.ResourceNames
			}
		}
		Expect(pinned).To(ConsistOf("demo-app"))

		var dep appsv1.Deployment
		Expect(k8sClient.Get(ctx, at(ns, name+"-k8s-mcp"), &dep)).To(Succeed())
		allowed, ok := envValue(dep.Spec.Template.Spec.Containers[0].Env, "K8SMCP_ALLOWED_NAMESPACES")
		Expect(ok).To(BeTrue())
		Expect(allowed).To(Equal(ns))
	})

	It("takes the RBAC with it when the scope empties", func() {
		var stored platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
		stored.Spec.Components.K8sMcp.Namespaces = nil
		stored.Spec.Components.K8sMcp.ArgoCDApps = nil
		Expect(k8sClient.Update(ctx, &stored)).To(Succeed())

		reconcileAgain()

		var reader rbacv1.Role
		Expect(errors.IsNotFound(k8sClient.Get(ctx, at(ns, name+"-k8s-mcp-reader"), &reader))).To(BeTrue())
		var argo rbacv1.Role
		Expect(errors.IsNotFound(k8sClient.Get(ctx, at(ns, name+"-k8s-mcp-argocd"), &argo))).To(BeTrue())
	})

	It("rejects egress without the drill and k8s-mcp without a scope", func() {
		bad := validPlatform("q-bad")
		bad.Namespace = ns
		bad.Spec.Components.AgentEgress.Enabled = ptr.To(true)
		err := k8sClient.Create(ctx, bad)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("spoofDrillPassedOn"))

		bad = validPlatform("q-bad")
		bad.Namespace = ns
		bad.Spec.Components.K8sMcp.Enabled = ptr.To(true)
		err = k8sClient.Create(ctx, bad)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("scope"))

		bad = validPlatform("q-bad")
		bad.Namespace = ns
		bad.Spec.Components.AgentEgress.SpoofDrillPassedOn = "yesterday"
		Expect(k8sClient.Create(ctx, bad)).NotTo(Succeed())
	})

	It("tears the browser quarantine down when switched off", func() {
		var stored platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
		stored.Spec.Components.BrowserService.Enabled = ptr.To(false)
		Expect(k8sClient.Update(ctx, &stored)).To(Succeed())

		reconcileAgain()
		markDeploymentReadyAt(ctx, ns, name+"-tool-gateway")
		reconcileAgain()

		var namespace corev1.Namespace
		err := k8sClient.Get(ctx, types.NamespacedName{Name: browserNS}, &namespace)
		if err == nil {
			Expect(namespace.DeletionTimestamp.IsZero()).To(BeFalse(),
				"the browser namespace must be on its way out")
		} else {
			Expect(errors.IsNotFound(err)).To(BeTrue())
		}

		var proxy appsv1.Deployment
		Expect(k8sClient.Get(ctx, at(egressNS, name+"-http-proxy"), &proxy)).To(Succeed(),
			"the proxy stays while agent egress still needs it")
	})
})
