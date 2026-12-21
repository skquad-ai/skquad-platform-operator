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

// Package llmgateway installs the LiteLLM gateway, the one door to every
// LLM provider.
package llmgateway

import (
	"context"
	"errors"
	"fmt"

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

type reconciler struct{ components.Runtime }

// LlmGateway is the llm-gateway component.
type LlmGateway struct{ reconciler }

func New(rt components.Runtime) LlmGateway { return LlmGateway{reconciler{rt}} }

func (LlmGateway) Enabled(*platformv1alpha1.SkquadPlatform) bool { return true }

func (c LlmGateway) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	ready, err := c.reconcileLlmGateway(ctx, p)
	if errors.Is(err, ErrOrphanedGatewayCredentials) {
		logf.FromContext(ctx).Info("refusing to reconcile", "reason", "orphaned gateway credentials")
		return []components.Status{{Name: platform.ComponentLlmGateway, Ready: false}}, &components.Degraded{
			Reason: "OrphanedGatewayCredentials",
			Message: fmt.Sprintf("the database volume exists but Secret %s, holding the LiteLLM master key, does not. "+
				"That key encrypts the provider credentials stored in the database, so a new one would leave "+
				"them unreadable. Restore that Secret, or delete the volume to start a new database.",
				platform.LlmGatewaySecretName(p)),
		}
	}
	if err != nil {
		return nil, err
	}
	return []components.Status{{Name: platform.ComponentLlmGateway, Ready: ready}}, nil
}

func (LlmGateway) Remove(context.Context, *platformv1alpha1.SkquadPlatform) error { return nil }
