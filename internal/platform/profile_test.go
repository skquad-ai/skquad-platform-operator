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

package platform_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/utils/ptr"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

var _ = Describe("Profiles", func() {
	withProfile := func(profile platformv1alpha1.Profile) *platformv1alpha1.SkquadPlatform {
		p := validPlatform("prof")
		p.Spec.Profile = profile
		return p
	}

	It("keeps the console and tool plane at minimal and nothing else", func() {
		p := withProfile(platformv1alpha1.ProfileMinimal)
		Expect(platform.WebConsoleEnabled(p)).To(BeTrue())
		Expect(platform.ToolPlaneEnabled(p)).To(BeTrue())
		Expect(platform.EmbedderEnabled(p)).To(BeFalse())
		Expect(platform.BrowserServiceEnabled(p)).To(BeFalse())
		Expect(platform.TerminalServiceEnabled(p)).To(BeFalse())
		Expect(platform.AgentEgressEnabled(p)).To(BeFalse())
	})

	It("adds the tool plane, embedder, browser and terminal at standard", func() {
		p := withProfile(platformv1alpha1.ProfileStandard)
		Expect(platform.WebConsoleEnabled(p)).To(BeTrue())
		Expect(platform.ToolPlaneEnabled(p)).To(BeTrue())
		Expect(platform.EmbedderEnabled(p)).To(BeTrue())
		Expect(platform.BrowserServiceEnabled(p)).To(BeTrue())
		Expect(platform.TerminalServiceEnabled(p)).To(BeTrue())
		Expect(platform.HTTPProxyEnabled(p)).To(BeTrue())
	})

	It("holds agent egress until the spoof drill is recorded", func() {
		p := withProfile(platformv1alpha1.ProfileStandard)
		Expect(platform.AgentEgressEnabled(p)).To(BeFalse())

		p.Spec.Components.AgentEgress.SpoofDrillPassedOn = "2026-12-21"
		Expect(platform.AgentEgressEnabled(p)).To(BeTrue())

		minimal := withProfile(platformv1alpha1.ProfileMinimal)
		minimal.Spec.Components.AgentEgress.SpoofDrillPassedOn = "2026-12-21"
		Expect(platform.AgentEgressEnabled(minimal)).To(BeFalse())
	})

	It("holds k8s-mcp until a scope names what it may touch", func() {
		p := withProfile(platformv1alpha1.ProfileStandard)
		Expect(platform.K8sMcpEnabled(p)).To(BeFalse())

		p.Spec.Components.K8sMcp.Namespaces = []string{"demo"}
		Expect(platform.K8sMcpEnabled(p)).To(BeTrue())

		argoOnly := withProfile(platformv1alpha1.ProfileStandard)
		argoOnly.Spec.Components.K8sMcp.ArgoCDApps = []string{"demo-app"}
		Expect(platform.K8sMcpEnabled(argoOnly)).To(BeTrue())

		minimal := withProfile(platformv1alpha1.ProfileMinimal)
		minimal.Spec.Components.K8sMcp.Namespaces = []string{"demo"}
		Expect(platform.K8sMcpEnabled(minimal)).To(BeFalse())
	})

	It("still turns a quarantined service on by its own switch", func() {
		p := withProfile(platformv1alpha1.ProfileMinimal)
		p.Spec.Components.AgentEgress.Enabled = ptr.To(true)
		p.Spec.Components.AgentEgress.SpoofDrillPassedOn = "2026-12-21"
		Expect(platform.AgentEgressEnabled(p)).To(BeTrue())
		Expect(platform.HTTPProxyEnabled(p)).To(BeTrue())

		off := withProfile(platformv1alpha1.ProfileStandard)
		off.Spec.Components.BrowserService.Enabled = ptr.To(false)
		off.Spec.Components.TerminalService.Enabled = ptr.To(false)
		Expect(platform.BrowserServiceEnabled(off)).To(BeFalse())
		Expect(platform.TerminalServiceEnabled(off)).To(BeFalse())
		Expect(platform.HTTPProxyEnabled(off)).To(BeFalse())
	})

	It("lets a component override the profile in both directions", func() {
		off := withProfile(platformv1alpha1.ProfileStandard)
		off.Spec.Components.Embedder.Enabled = ptr.To(false)
		Expect(platform.EmbedderEnabled(off)).To(BeFalse())
		Expect(platform.WebConsoleEnabled(off)).To(BeTrue())

		on := withProfile(platformv1alpha1.ProfileMinimal)
		on.Spec.Components.BrowserService.Enabled = ptr.To(true)
		Expect(platform.BrowserServiceEnabled(on)).To(BeTrue())
		Expect(platform.EmbedderEnabled(on)).To(BeFalse())

		noTools := withProfile(platformv1alpha1.ProfileMinimal)
		noTools.Spec.Components.ToolGateway.Enabled = ptr.To(false)
		Expect(platform.ToolPlaneEnabled(noTools)).To(BeFalse())

		noUI := withProfile(platformv1alpha1.ProfileMinimal)
		noUI.Spec.Components.WebConsole.Enabled = ptr.To(false)
		Expect(platform.WebConsoleEnabled(noUI)).To(BeFalse())
	})

	It("treats an unset profile as standard", func() {
		p := validPlatform("prof")
		p.Spec.Profile = ""
		Expect(platform.WebConsoleEnabled(p)).To(BeTrue())
		Expect(platform.ToolPlaneEnabled(p)).To(BeTrue())
		Expect(platform.BrowserServiceEnabled(p)).To(BeTrue())
	})
})
