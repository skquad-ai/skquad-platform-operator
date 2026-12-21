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

// Package skquadoperator installs the upstream skquad operator, which
// reconciles squads and agents.
package skquadoperator

import (
	"context"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

type reconciler struct{ components.Runtime }

// Operator is the skquad-operator component.
type Operator struct{ reconciler }

func New(rt components.Runtime) Operator { return Operator{reconciler{rt}} }

func (Operator) Enabled(*platformv1alpha1.SkquadPlatform) bool { return true }

func (c Operator) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	ready, err := c.reconcileSkquadOperator(ctx, p)
	if err != nil {
		return nil, err
	}
	return []components.Status{{Name: platform.ComponentOperator, Ready: ready}}, nil
}

func (Operator) Remove(context.Context, *platformv1alpha1.SkquadPlatform) error { return nil }
