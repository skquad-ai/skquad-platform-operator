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

// Package terminalservice installs the terminal service and its step-ca.
package terminalservice

import (
	"context"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

type reconciler struct{ components.Runtime }

// TerminalService is the terminal-service component.
type TerminalService struct{ reconciler }

func New(rt components.Runtime) TerminalService { return TerminalService{reconciler{rt}} }

func (TerminalService) Enabled(p *platformv1alpha1.SkquadPlatform) bool {
	return platform.TerminalServiceEnabled(p)
}

func (c TerminalService) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	ready, err := c.reconcileTerminalService(ctx, p)
	if err != nil {
		return nil, err
	}
	return []components.Status{{Name: platform.ComponentTerminalService, Ready: ready}}, nil
}

func (c TerminalService) Remove(ctx context.Context, p *platformv1alpha1.SkquadPlatform) error {
	return c.removeTerminalService(ctx, p)
}
