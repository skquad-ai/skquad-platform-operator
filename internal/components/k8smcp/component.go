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

// Package k8smcp installs the scoped Kubernetes MCP server.
package k8smcp

import (
	"context"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

type reconciler struct{ components.Runtime }

// K8sMcp is the k8s-mcp component.
type K8sMcp struct{ reconciler }

func New(rt components.Runtime) K8sMcp { return K8sMcp{reconciler{rt}} }

func (K8sMcp) Enabled(p *platformv1alpha1.SkquadPlatform) bool {
	return platform.K8sMcpEnabled(p)
}

func (c K8sMcp) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	ready, err := c.reconcileK8sMcp(ctx, p)
	if err != nil {
		return nil, err
	}
	return []components.Status{{Name: platform.ComponentK8sMcp, Ready: ready}}, nil
}

func (c K8sMcp) Remove(ctx context.Context, p *platformv1alpha1.SkquadPlatform) error {
	return c.removeK8sMcp(ctx, p)
}

// CleanStaleRBAC removes the named role and its bindings from namespaces the
// keep predicate does not claim. The finalizer uses it with a predicate that
// keeps nothing.
func CleanStaleRBAC(
	ctx context.Context, rt components.Runtime, p *platformv1alpha1.SkquadPlatform,
	name string, keep func(namespace string) bool,
) error {
	return reconciler{rt}.cleanStaleK8sMcpRBAC(ctx, p, name, keep)
}
