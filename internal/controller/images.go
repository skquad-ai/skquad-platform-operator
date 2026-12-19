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
	"fmt"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// Image repository names, as upstream publishes them. They are appended to
// spec.registry so one setting repoints a whole platform at a mirror.
const (
	repoApiServer    = "skquad-api-server"
	repoLlmGateway   = "skquad-llm-gateway"
	repoToolGateway  = "skquad-tool-gateway"
	repoAgentRuntime = "skquad-agent-runtime"
	repoWeb          = "skquad-web"
	repoEmbedder     = "skquad-embedder"
	repoOperator     = "skquad-operator"
)

// defaultRegistry is the organisation namespace upstream publishes to:
// GHCR_NAMESPACE in its images workflow. The personal namespace this
// replaced carries only latest and sha- tags, so spec.version could name
// a release there and still not resolve.
const defaultRegistry = "ghcr.io/skquad-ai"

// componentImage resolves one component's image. A digest pins the exact
// bytes and wins over the platform version; a version is only a tag, and a
// tag can move under a running platform.
func componentImage(p *platformv1alpha1.SkquadPlatform, repo string, spec platformv1alpha1.ComponentSpec) string {
	registry := p.Spec.Registry
	if registry == "" {
		registry = defaultRegistry
	}
	if spec.ImageDigest != "" {
		return fmt.Sprintf("%s/%s@%s", registry, repo, spec.ImageDigest)
	}
	return fmt.Sprintf("%s/%s:%s", registry, repo, p.Spec.Version)
}
