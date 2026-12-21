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

// Package postgres installs the bundled PostgreSQL, or waits for an
// external database to be reachable.
package postgres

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

// Postgres is the database component, bundled or external.
type Postgres struct{ reconciler }

func New(rt components.Runtime) Postgres { return Postgres{reconciler{rt}} }

func (Postgres) Enabled(*platformv1alpha1.SkquadPlatform) bool { return true }

func (c Postgres) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	var ready bool
	var err error
	if p.Spec.Database.Mode == platformv1alpha1.DatabaseExternal {
		ready, err = c.externalDatabaseReady(ctx, p)
	} else {
		ready, err = c.reconcileBundledPostgres(ctx, p)
	}
	if errors.Is(err, ErrOrphanedPostgresVolume) {
		logf.FromContext(ctx).Info("refusing to reconcile", "reason", "orphaned postgres volume")
		return []components.Status{{Name: platform.ComponentPostgres, Ready: false}}, &components.Degraded{
			Reason: "OrphanedDatabaseVolume",
			Message: fmt.Sprintf("the volume data-%s-0 exists but Secret %s, which held its password, does not. "+
				"Postgres stores only a hash, so the password cannot be recovered. "+
				"Restore that Secret to keep the data, or delete the volume to start a new database.",
				platform.PostgresName(p), platform.PostgresSecretName(p)),
		}
	}
	if err != nil {
		return nil, err
	}
	return []components.Status{{Name: platform.ComponentPostgres, Ready: ready}}, nil
}

func (Postgres) Remove(context.Context, *platformv1alpha1.SkquadPlatform) error { return nil }
