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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// envValue reads one variable out of a rendered container environment.
// Returns ok=false when the variable was not rendered at all, which is a
// different thing from being rendered empty.
func envValue(env []corev1.EnvVar, name string) (string, bool) {
	for _, e := range env {
		if e.Name == name {
			return e.Value, true
		}
	}
	return "", false
}

var _ = Describe("Auth mode", func() {
	ctx := context.Background()

	devPlatform := func(name string) *platformv1alpha1.SkquadPlatform {
		p := validPlatform(name)
		p.Spec.AuthMode = "dev"
		p.Spec.OIDC = nil
		return p
	}

	tokenPlatform := func(name string) *platformv1alpha1.SkquadPlatform {
		p := validPlatform(name)
		p.Spec.AuthMode = "token"
		p.Spec.OIDC = nil
		return p
	}

	Describe("what the API will accept", func() {
		AfterEach(func() {
			// Specs here create at most one platform and some are meant to
			// fail; clean up whatever landed.
			for _, n := range []string{"auth-dev-ok", "auth-dev-bare", "auth-dev-remote", "auth-oidc-dev",
				"auth-token-bare", "auth-token-default", "auth-oidc-token"} {
				p := &platformv1alpha1.SkquadPlatform{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
				}
				_ = k8sClient.Delete(ctx, p)
			}
		})

		It("refuses dev mode that nobody acknowledged", func() {
			// The whole safety property: dev mode makes every caller a
			// platform admin, so it must never be reachable by a typo in
			// one field or by copying a sample.
			err := k8sClient.Create(ctx, devPlatform("auth-dev-bare"))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("acknowledgeInsecure"))
		})

		It("refuses dev mode acknowledged as false", func() {
			p := devPlatform("auth-dev-bare")
			p.Spec.DevAuth = &platformv1alpha1.DevAuthSpec{AcknowledgeInsecure: false}
			// Writing the field but setting it false is still not consent.
			Expect(k8sClient.Create(ctx, p)).NotTo(Succeed())
		})

		It("accepts dev mode that was acknowledged, with no issuer", func() {
			p := devPlatform("auth-dev-ok")
			p.Spec.DevAuth = &platformv1alpha1.DevAuthSpec{AcknowledgeInsecure: true}
			// A local cluster has no identity provider, so this is the
			// combination the gap was about.
			Expect(k8sClient.Create(ctx, p)).To(Succeed())
		})

		It("refuses devAuth alongside oidc, so the settings cannot disagree", func() {
			p := validPlatform("auth-oidc-dev")
			p.Spec.DevAuth = &platformv1alpha1.DevAuthSpec{AcknowledgeInsecure: true}
			Expect(k8sClient.Create(ctx, p)).NotTo(Succeed())
		})

		It("still refuses oidc mode with no issuer", func() {
			p := validPlatform("auth-dev-bare")
			p.Spec.OIDC = nil
			// Guarding the new mode must not have loosened the old one.
			Expect(k8sClient.Create(ctx, p)).NotTo(Succeed())
		})

		It("accepts token mode with no auth configuration at all", func() {
			// The whole point of the mode: a cluster with no identity
			// provider gets a platform that still requires a sign-in.
			Expect(k8sClient.Create(ctx, tokenPlatform("auth-token-bare"))).To(Succeed())
		})

		It("defaults a platform that names no auth mode to token", func() {
			// The Go struct cannot leave authMode out (it is not omitempty),
			// so write the YAML a person would: no authMode key at all.
			u := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "platform.skquad.ai/v1alpha1",
				"kind":       "SkquadPlatform",
				"metadata":   map[string]any{"name": "auth-token-default", "namespace": "default"},
				"spec": map[string]any{
					"version":  "0.2",
					"database": map[string]any{"mode": "Bundled"},
				},
			}}
			Expect(k8sClient.Create(ctx, u)).To(Succeed())

			var stored platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx,
				client.ObjectKey{Name: "auth-token-default", Namespace: "default"}, &stored)).To(Succeed())
			// The default must be the mode with a sign-in, never dev.
			Expect(stored.Spec.AuthMode).To(Equal("token"))
		})

		It("refuses tokenAuth alongside oidc, so the settings cannot disagree", func() {
			p := validPlatform("auth-oidc-token")
			p.Spec.TokenAuth = &platformv1alpha1.TokenAuthSpec{Audience: "other"}
			Expect(k8sClient.Create(ctx, p)).NotTo(Succeed())
		})
	})

	Describe("what the api-server is told", func() {
		r := func() *SkquadPlatformReconciler {
			return &SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		}

		It("renders the issuer and no dev switch in oidc mode", func() {
			env := r().apiServerEnv(validPlatform("auth-env-oidc"))

			mode, ok := envValue(env, "SKQUAD_AUTH_MODE")
			Expect(ok).To(BeTrue())
			Expect(mode).To(Equal("oidc"))

			issuer, ok := envValue(env, "SKQUAD_OIDC_ISSUER")
			Expect(ok).To(BeTrue())
			Expect(issuer).To(Equal("https://issuer.invalid/realms/skquad"))

			_, ok = envValue(env, "SKQUAD_DEV_AUTH_ALLOW_REMOTE")
			Expect(ok).To(BeFalse(), "the dev switch must not appear in oidc mode")
		})

		It("renders dev mode without any OIDC settings", func() {
			p := devPlatform("auth-env-dev")
			p.Spec.DevAuth = &platformv1alpha1.DevAuthSpec{AcknowledgeInsecure: true}
			env := r().apiServerEnv(p)

			mode, _ := envValue(env, "SKQUAD_AUTH_MODE")
			Expect(mode).To(Equal("dev"))

			// An issuer left over from a mode switch would be read by an
			// api-server image that validates it regardless of mode.
			_, ok := envValue(env, "SKQUAD_OIDC_ISSUER")
			Expect(ok).To(BeFalse())
			_, ok = envValue(env, "SKQUAD_OIDC_AUDIENCE")
			Expect(ok).To(BeFalse())
		})

		It("keeps dev mode on loopback unless allowRemote is set", func() {
			p := devPlatform("auth-env-dev")
			p.Spec.DevAuth = &platformv1alpha1.DevAuthSpec{AcknowledgeInsecure: true}

			_, ok := envValue(r().apiServerEnv(p), "SKQUAD_DEV_AUTH_ALLOW_REMOTE")
			Expect(ok).To(BeFalse(), "absent means loopback only, which is the safer default")

			p.Spec.DevAuth.AllowRemote = true
			value, ok := envValue(r().apiServerEnv(p), "SKQUAD_DEV_AUTH_ALLOW_REMOTE")
			Expect(ok).To(BeTrue())
			Expect(value).To(Equal("true"))
		})

		It("renders the audience and allow list in token mode", func() {
			p := tokenPlatform("auth-env-token")
			env := r().apiServerEnv(p)

			mode, _ := envValue(env, "SKQUAD_AUTH_MODE")
			Expect(mode).To(Equal("token"))

			audience, ok := envValue(env, "SKQUAD_TOKEN_AUTH_AUDIENCE")
			Expect(ok).To(BeTrue())
			Expect(audience).To(Equal("skquad-console"))

			admins, ok := envValue(env, "SKQUAD_TOKEN_AUTH_ADMINS")
			Expect(ok).To(BeTrue())
			Expect(admins).To(Equal("system:serviceaccount:default:auth-env-token-admin"))

			// Settings of the other modes must not leak into this one.
			_, ok = envValue(env, "SKQUAD_OIDC_ISSUER")
			Expect(ok).To(BeFalse())
			_, ok = envValue(env, "SKQUAD_DEV_AUTH_ALLOW_REMOTE")
			Expect(ok).To(BeFalse())
		})

		It("widens the allow list with additionalAdmins, never replacing the admin", func() {
			p := tokenPlatform("auth-env-token")
			p.Spec.TokenAuth = &platformv1alpha1.TokenAuthSpec{
				Audience:         "my-console",
				AdditionalAdmins: []string{"system:serviceaccount:ops:oncall"},
			}
			env := r().apiServerEnv(p)

			audience, _ := envValue(env, "SKQUAD_TOKEN_AUTH_AUDIENCE")
			Expect(audience).To(Equal("my-console"))
			admins, _ := envValue(env, "SKQUAD_TOKEN_AUTH_ADMINS")
			Expect(admins).To(Equal(
				"system:serviceaccount:default:auth-env-token-admin,system:serviceaccount:ops:oncall"))
		})

		It("renders no token settings in oidc mode", func() {
			env := r().apiServerEnv(validPlatform("auth-env-oidc"))
			_, ok := envValue(env, "SKQUAD_TOKEN_AUTH_AUDIENCE")
			Expect(ok).To(BeFalse())
			_, ok = envValue(env, "SKQUAD_TOKEN_AUTH_ADMINS")
			Expect(ok).To(BeFalse())
		})

		It("never renders the dev switch in oidc mode even if devAuth is set", func() {
			// The API rejects this combination, but the renderer must not
			// depend on that: a CRD upgrade could land on stored objects
			// that predate the rule.
			p := validPlatform("auth-env-mixed")
			p.Spec.DevAuth = &platformv1alpha1.DevAuthSpec{
				AcknowledgeInsecure: true,
				AllowRemote:         true,
			}
			_, ok := envValue(r().apiServerEnv(p), "SKQUAD_DEV_AUTH_ALLOW_REMOTE")
			Expect(ok).To(BeFalse())
		})
	})
})
