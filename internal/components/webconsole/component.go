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

// Package webconsole installs the web console and the embedder behind
// memory search.
package webconsole

import (
	"context"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

type reconciler struct{ components.Runtime }

// Console is the web-console component.
type Console struct{ reconciler }

func NewConsole(rt components.Runtime) Console { return Console{reconciler{rt}} }

func (Console) Enabled(p *platformv1alpha1.SkquadPlatform) bool {
	return platform.WebConsoleEnabled(p)
}

func (c Console) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	ready, err := c.reconcileWebConsole(ctx, p)
	if err != nil {
		return nil, err
	}
	return []components.Status{{Name: platform.ComponentWebConsole, Ready: ready}}, nil
}

func (c Console) Remove(ctx context.Context, p *platformv1alpha1.SkquadPlatform) error {
	return c.removeWebConsole(ctx, p)
}

// Embedder is the embedder component.
type Embedder struct{ reconciler }

func NewEmbedder(rt components.Runtime) Embedder { return Embedder{reconciler{rt}} }

func (Embedder) Enabled(p *platformv1alpha1.SkquadPlatform) bool {
	return platform.EmbedderEnabled(p)
}

func (c Embedder) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	ready, err := c.reconcileEmbedder(ctx, p)
	if err != nil {
		return nil, err
	}
	return []components.Status{{Name: platform.ComponentEmbedder, Ready: ready}}, nil
}

func (c Embedder) Remove(ctx context.Context, p *platformv1alpha1.SkquadPlatform) error {
	return c.removeEmbedder(ctx, p)
}
