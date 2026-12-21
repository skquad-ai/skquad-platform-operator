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

// Package toolplane installs the tool gateway and the fence canary that
// proves the egress NetworkPolicy is enforced.
package toolplane

import (
	"context"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/types"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

// CanaryPatience is how long the fence canary may stay unready before the
// platform reports Degraded instead of waiting.
var CanaryPatience = 10 * time.Minute

type reconciler struct{ components.Runtime }

// ToolPlane is the tool-gateway plus fence-canary component.
type ToolPlane struct{ reconciler }

func New(rt components.Runtime) ToolPlane { return ToolPlane{reconciler{rt}} }

func (ToolPlane) Enabled(p *platformv1alpha1.SkquadPlatform) bool {
	return platform.ToolPlaneEnabled(p)
}

func (c ToolPlane) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	toolReady, canaryReady, err := c.reconcileToolPlane(ctx, p)
	if err != nil {
		return nil, err
	}
	statuses := []components.Status{
		{Name: platform.ComponentFenceCanary, Ready: canaryReady},
		{Name: platform.ComponentToolGateway, Ready: toolReady},
	}
	if msg := c.canaryStuck(ctx, p, canaryReady); msg != "" {
		return statuses, &components.Degraded{Reason: "FenceCanaryNotPassing", Message: msg}
	}
	return statuses, nil
}

func (c ToolPlane) Remove(ctx context.Context, p *platformv1alpha1.SkquadPlatform) error {
	return c.removeToolPlane(ctx, p)
}

func (r reconciler) canaryStuck(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform, canaryReady bool,
) string {
	if canaryReady {
		return ""
	}
	var dep appsv1.Deployment
	key := types.NamespacedName{Name: platform.FenceCanaryName(p), Namespace: p.Namespace}
	if err := r.Get(ctx, key, &dep); err != nil {
		return ""
	}
	waited := time.Since(dep.CreationTimestamp.Time).Round(time.Minute)
	if waited < CanaryPatience {
		return ""
	}
	return fmt.Sprintf("the fence canary has not passed in %s. It passes only once the egress "+
		"NetworkPolicy provably blocks traffic, so either its pods are not running, or the CNI "+
		"does not enforce NetworkPolicy — kind's and minikube's defaults do not. Without "+
		"enforcement the tool gateway stays unready: install an enforcing CNI, or use the "+
		"minimal profile, which has no tool plane.", waited)
}
