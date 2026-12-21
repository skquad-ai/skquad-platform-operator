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

// Package apiserver installs the skquad control plane API.
package apiserver

import (
	"context"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

type reconciler struct{ components.Runtime }

// ApiServer is the api-server component.
type ApiServer struct{ reconciler }

func New(rt components.Runtime) ApiServer { return ApiServer{reconciler{rt}} }

func (ApiServer) Enabled(*platformv1alpha1.SkquadPlatform) bool { return true }

func (c ApiServer) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	ready, err := c.reconcileApiServer(ctx, p)
	if err != nil {
		return nil, err
	}
	return []components.Status{{Name: platform.ComponentApiServer, Ready: ready}}, nil
}

func (ApiServer) Remove(context.Context, *platformv1alpha1.SkquadPlatform) error { return nil }
