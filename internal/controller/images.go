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
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const (
	repoApiServer    = "skquad-api-server"
	repoLlmGateway   = "skquad-llm-gateway"
	repoToolGateway  = "skquad-tool-gateway"
	repoAgentRuntime = "skquad-agent-runtime"
	repoWeb          = "skquad-web"
	repoEmbedder     = "skquad-embedder"
	repoOperator     = "skquad-operator"
	repoBrowser      = "skquad-browser-service"
	repoHTTPProxy    = "skquad-http-proxy"
	repoTerminal     = "skquad-terminal-service"
	repoK8sMcp       = "skquad-k8s-mcp"
)

const stepCAImage = "smallstep/step-ca:0.28.2"

const defaultRegistry = "ghcr.io/skquad-ai"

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

var seriesTag = regexp.MustCompile(`^v?\d+(\.\d+)?$`)

func pullPolicy(image string) corev1.PullPolicy {
	if strings.Contains(image, "@") {
		return corev1.PullIfNotPresent
	}
	tag := ""
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		tag = image[i+1:]
	}
	if tag == "" || tag == "latest" || seriesTag.MatchString(tag) {
		return corev1.PullAlways
	}
	return corev1.PullIfNotPresent
}
