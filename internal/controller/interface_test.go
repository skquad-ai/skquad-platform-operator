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
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

var _ = Describe("Interface phase", func() {
	ctx := context.Background()

	const name = "iface"
	key := types.NamespacedName{Name: name, Namespace: "default"}

	named := func(n string) types.NamespacedName {
		return types.NamespacedName{Name: n, Namespace: "default"}
	}

	// driveToInterface walks the platform through every earlier gate, so
	// the interface phase is actually reached.
	driveToInterface := func(p *platformv1alpha1.SkquadPlatform) {
		GinkgoHelper()
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		_, err := reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		markPostgresReady(ctx, name)
		_, err = reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		markDeploymentReady(ctx, name+"-api-server")
		markDeploymentReady(ctx, name+"-llm-gateway")
		_, err = reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		markDeploymentReady(ctx, name+"-tool-gateway")
		markDeploymentReady(ctx, name+"-fence-canary")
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

	It("runs the console and embedder at the standard profile", func() {
		driveToInterface(validPlatform(name))

		var web appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-web"), &web)).To(Succeed())
		// Server-side rendering calls the api-server inside the cluster.
		value, ok := envValue(web.Spec.Template.Spec.Containers[0].Env, "SKQUAD_API_BASE_URL")
		Expect(ok).To(BeTrue())
		Expect(value).To(Equal("http://" + name + "-api-server.default.svc.cluster.local/api/v1"))

		var embedder appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-embedder"), &embedder)).To(Succeed())
		// Two copies of the model would want twice the memory, and on a
		// GPU node they would contend for the same device.
		Expect(embedder.Spec.Strategy.Type).To(Equal(appsv1.RecreateDeploymentStrategyType))
		// Loading the model takes minutes on CPU; a short threshold would
		// restart a pod that is working.
		Expect(embedder.Spec.Template.Spec.Containers[0].ReadinessProbe.FailureThreshold).
			To(Equal(int32(60)))
	})

	It("tells the control plane where the embedder is, only when it runs", func() {
		driveToInterface(validPlatform(name))

		var api appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-api-server"), &api)).To(Succeed())
		env := api.Spec.Template.Spec.Containers[0].Env

		enabled, _ := envValue(env, "SKQUAD_MEMORY_EMBEDDINGS_ENABLED")
		Expect(enabled).To(Equal("true"))
		url, ok := envValue(env, "SKQUAD_MEMORY_EMBEDDER_URL")
		Expect(ok).To(BeTrue())
		Expect(url).To(ContainSubstring(name + "-embedder"))
	})

	It("switches memory embeddings off when the embedder is disabled", func() {
		p := validPlatform(name)
		p.Spec.Components.Embedder.Enabled = ptrTo(false)
		driveToInterface(p)

		var api appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-api-server"), &api)).To(Succeed())
		env := api.Spec.Template.Spec.Containers[0].Env

		enabled, _ := envValue(env, "SKQUAD_MEMORY_EMBEDDINGS_ENABLED")
		// Pointing it at a Service that is not there would make every
		// memory write fail slowly instead of being plainly off.
		Expect(enabled).To(Equal("false"))
		_, ok := envValue(env, "SKQUAD_MEMORY_EMBEDDER_URL")
		Expect(ok).To(BeFalse())

		var dep appsv1.Deployment
		err := k8sClient.Get(ctx, named(name+"-embedder"), &dep)
		Expect(errors.IsNotFound(err)).To(BeTrue())
	})

	It("takes a component away when it is switched off later", func() {
		driveToInterface(validPlatform(name))

		var dep appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-embedder"), &dep)).To(Succeed())

		var stored platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
		stored.Spec.Components.Embedder.Enabled = ptrTo(false)
		Expect(k8sClient.Update(ctx, &stored)).To(Succeed())

		// Switching the embedder off also rewrites the api-server's
		// environment, so the control plane starts rolling and the phase
		// ordering holds there until it settles. The removal happens on
		// the pass after that, not this one.
		_, err := reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		markDeploymentReady(ctx, name+"-api-server")
		_, err = reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())

		// Reconciliation is level-triggered, so "not in the spec" has to
		// mean gone, not left running from the previous profile.
		err = k8sClient.Get(ctx, named(name+"-embedder"), &dep)
		Expect(errors.IsNotFound(err)).To(BeTrue())
		var svc corev1.Service
		err = k8sClient.Get(ctx, named(name+"-embedder"), &svc)
		Expect(errors.IsNotFound(err)).To(BeTrue())
	})

	It("wires the console for token sign-in and makes the admin account", func() {
		p := validPlatform(name)
		p.Spec.AuthMode = platformv1alpha1.AuthModeToken
		p.Spec.OIDC = nil
		driveToInterface(p)

		var web appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-web"), &web)).To(Succeed())
		env := web.Spec.Template.Spec.Containers[0].Env

		// Without the forwarder nothing routes the browser's API calls on a
		// plain port-forward, and every console page fails with "Not Found".
		forward, ok := envValue(env, "SKQUAD_API_FORWARD")
		Expect(ok).To(BeTrue())
		Expect(forward).To(Equal("true"))

		hint, ok := envValue(env, "SKQUAD_TOKEN_HINT")
		Expect(ok).To(BeTrue())
		Expect(hint).To(Equal(
			"kubectl -n default create token " + name + "-admin --audience=skquad-console --duration=8h"))

		// The account the hint mints tokens for has to exist, and must never
		// mount its own token into anything.
		var sa corev1.ServiceAccount
		Expect(k8sClient.Get(ctx, named(name+"-admin"), &sa)).To(Succeed())
		Expect(sa.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
	})

	It("does not forward the console API outside token mode", func() {
		driveToInterface(validPlatform(name))

		var web appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-web"), &web)).To(Succeed())
		env := web.Spec.Template.Spec.Containers[0].Env
		_, ok := envValue(env, "SKQUAD_API_FORWARD")
		Expect(ok).To(BeFalse())
		_, ok = envValue(env, "SKQUAD_TOKEN_HINT")
		Expect(ok).To(BeFalse())

		// And an oidc platform gets no sign-in account to find.
		var sa corev1.ServiceAccount
		err := k8sClient.Get(ctx, named(name+"-admin"), &sa)
		Expect(errors.IsNotFound(err)).To(BeTrue())
	})

	It("gives the console no login settings in dev mode", func() {
		p := validPlatform(name)
		p.Spec.AuthMode = platformv1alpha1.AuthModeDev
		p.Spec.OIDC = nil
		p.Spec.DevAuth = &platformv1alpha1.DevAuthSpec{AcknowledgeInsecure: true}
		driveToInterface(p)

		var web appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-web"), &web)).To(Succeed())
		// There is nothing to log in to, so offering a login would only
		// fail confusingly.
		_, ok := envValue(web.Spec.Template.Spec.Containers[0].Env, "SKQUAD_OIDC_ISSUER")
		Expect(ok).To(BeFalse())
	})

	It("builds the console redirect from the public origin", func() {
		p := validPlatform(name)
		p.Spec.Components.WebConsole.PublicBaseURL = "https://skquad.example.com"
		driveToInterface(p)

		var web appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-web"), &web)).To(Succeed())
		env := web.Spec.Template.Spec.Containers[0].Env

		// Without the public origin Next.js builds redirects from its own
		// bind address and sends people to localhost.
		value, ok := envValue(env, "SKQUAD_PUBLIC_BASE_URL")
		Expect(ok).To(BeTrue())
		Expect(value).To(Equal("https://skquad.example.com"))

		redirect, ok := envValue(env, "SKQUAD_OIDC_REDIRECT_URL")
		Expect(ok).To(BeTrue())
		Expect(redirect).To(Equal("https://skquad.example.com/auth/callback"))
	})
})
