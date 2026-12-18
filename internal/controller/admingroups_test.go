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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

var _ = Describe("OIDC admin groups", func() {
	ctx := context.Background()

	AfterEach(func() {
		for _, n := range []string{"ag-none", "ag-set", "ag-bg"} {
			_ = k8sClient.Delete(ctx, &platformv1alpha1.SkquadPlatform{
				ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
			})
		}
	})

	It("refuses an oidc platform nobody could administer", func() {
		p := validPlatform("ag-none")
		p.Spec.OIDC.AdminGroups = nil
		// It would start, authenticate people, and give every one of them
		// no admin rights and no way to grant any.
		err := k8sClient.Create(ctx, p)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("adminGroups"))
	})

	It("accepts an oidc platform with an admin group", func() {
		p := validPlatform("ag-set")
		p.Spec.OIDC.AdminGroups = []string{"skquad-admins"}
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
	})

	It("accepts no admin group when break-glass is the admin path", func() {
		p := validPlatform("ag-bg")
		p.Spec.OIDC.AdminGroups = nil
		p.Spec.BreakGlass = &platformv1alpha1.BreakGlassSpec{
			Enabled:           true,
			AllowedCIDRs:      []string{"10.0.0.0/8"},
			CredentialsSecret: &platformv1alpha1.SecretKeyRef{Name: "bg", Key: "password-hash"},
		}
		// Break-glass is a real admin path, so this platform is
		// administrable even with no group mapping.
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
	})

	It("renders the groups as the comma-joined list the api-server parses", func() {
		r := &SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		p := validPlatform("ag-env")
		p.Spec.OIDC.AdminGroups = []string{"skquad-admins", "platform-team"}

		value, ok := envValue(r.apiServerEnv(p), "SKQUAD_OIDC_ADMIN_GROUPS")
		Expect(ok).To(BeTrue())
		Expect(value).To(Equal("skquad-admins,platform-team"))
	})

	It("renders no admin groups in dev mode", func() {
		r := &SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		p := validPlatform("ag-env")
		p.Spec.AuthMode = platformv1alpha1.AuthModeDev
		p.Spec.OIDC = nil
		p.Spec.DevAuth = &platformv1alpha1.DevAuthSpec{AcknowledgeInsecure: true}

		_, ok := envValue(r.apiServerEnv(p), "SKQUAD_OIDC_ADMIN_GROUPS")
		Expect(ok).To(BeFalse())
	})
})
