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
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
	corev1 "k8s.io/api/core/v1"
)

var _ = Describe("Pull policy", func() {
	It("pulls mutable tags always and pins never", func() {
		always := []string{
			"ghcr.io/skquad-ai/skquad-api-server:latest",
			"ghcr.io/skquad-ai/skquad-api-server:0.2",
			"ghcr.io/skquad-ai/skquad-api-server:v1",
			"ghcr.io/skquad-ai/skquad-api-server",
		}
		ifNotPresent := []string{
			"ghcr.io/skquad-ai/skquad-api-server:0.2.715",
			"ghcr.io/skquad-ai/skquad-api-server:v0.2.715",
			"localhost/skquad-api-server:arm64",
			"pgvector/pgvector:pg17",
			"ghcr.io/skquad-ai/skquad-api-server@sha256:0ca8c7787caa95832cf5259e54c945f7a44f6bfa2f674be456328c54cf164431",
		}
		for _, image := range always {
			Expect(platform.PullPolicy(image)).To(Equal(corev1.PullAlways), image)
		}
		for _, image := range ifNotPresent {
			Expect(platform.PullPolicy(image)).To(Equal(corev1.PullIfNotPresent), image)
		}
	})

	It("keeps a registry with a port from looking like a tag", func() {
		Expect(platform.PullPolicy("registry.local:5000/skquad-api-server")).To(Equal(corev1.PullAlways))
		Expect(platform.PullPolicy("registry.local:5000/skquad-api-server:0.2.715")).To(Equal(corev1.PullIfNotPresent))
	})
})
