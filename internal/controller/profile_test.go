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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

var _ = Describe("Profiles", func() {
	withProfile := func(profile platformv1alpha1.Profile) *platformv1alpha1.SkquadPlatform {
		p := validPlatform("prof")
		p.Spec.Profile = profile
		return p
	}

	It("runs only the control plane and its gateways at minimal", func() {
		p := withProfile(platformv1alpha1.ProfileMinimal)
		Expect(webConsoleEnabled(p)).To(BeFalse())
		Expect(embedderEnabled(p)).To(BeFalse())
		Expect(browserServiceEnabled(p)).To(BeFalse())
		Expect(terminalServiceEnabled(p)).To(BeFalse())
		Expect(agentEgressEnabled(p)).To(BeFalse())
	})

	It("adds the console and embedder at standard", func() {
		p := withProfile(platformv1alpha1.ProfileStandard)
		Expect(webConsoleEnabled(p)).To(BeTrue())
		Expect(embedderEnabled(p)).To(BeTrue())
		// The quarantined services stay off: they need namespaces and
		// policies of their own.
		Expect(browserServiceEnabled(p)).To(BeFalse())
		Expect(terminalServiceEnabled(p)).To(BeFalse())
	})

	It("adds the quarantined services at complete", func() {
		p := withProfile(platformv1alpha1.ProfileComplete)
		Expect(webConsoleEnabled(p)).To(BeTrue())
		Expect(embedderEnabled(p)).To(BeTrue())
		Expect(browserServiceEnabled(p)).To(BeTrue())
		Expect(terminalServiceEnabled(p)).To(BeTrue())
		Expect(agentEgressEnabled(p)).To(BeTrue())
	})

	It("leaves k8s-mcp off at every profile", func() {
		for _, profile := range []platformv1alpha1.Profile{
			platformv1alpha1.ProfileMinimal,
			platformv1alpha1.ProfileStandard,
			platformv1alpha1.ProfileComplete,
		} {
			// It is only useful with an explicit namespace scope and app
			// allowlist, and fails closed without them. Nobody should get
			// it by picking a profile.
			Expect(k8sMcpEnabled(withProfile(profile))).To(BeFalse(), string(profile))
		}
	})

	It("lets a component override the profile in both directions", func() {
		off := withProfile(platformv1alpha1.ProfileStandard)
		off.Spec.Components.Embedder.Enabled = ptrTo(false)
		// There is no arm64 embedder image upstream, so a local install
		// has to be able to turn it off without dropping to minimal.
		Expect(embedderEnabled(off)).To(BeFalse())
		Expect(webConsoleEnabled(off)).To(BeTrue())

		on := withProfile(platformv1alpha1.ProfileMinimal)
		on.Spec.Components.WebConsole.Enabled = ptrTo(true)
		Expect(webConsoleEnabled(on)).To(BeTrue())
		Expect(embedderEnabled(on)).To(BeFalse())
	})

	It("treats an unset profile as standard", func() {
		p := validPlatform("prof")
		p.Spec.Profile = ""
		Expect(webConsoleEnabled(p)).To(BeTrue())
		Expect(browserServiceEnabled(p)).To(BeFalse())
	})
})
