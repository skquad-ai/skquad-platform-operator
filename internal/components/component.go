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

// Package components holds the contract every platform component implements,
// and the machinery they share: apply helpers, readiness checks and the
// quarantine-namespace plumbing. The controller only sequences components;
// everything a component does to the cluster starts here.
package components

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// Runtime is what a component needs to touch the cluster.
type Runtime struct {
	client.Client
	Scheme *runtime.Scheme
}

// Status reports one named entry of the platform's component list.
type Status struct {
	Name  string
	Ready bool
}

// Component is one installable piece of the platform. The controller calls
// Reconcile when Enabled and Remove when not, and never orders components
// itself: the phase list does.
type Component interface {
	// Enabled says whether this platform wants the component at all.
	Enabled(p *platformv1alpha1.SkquadPlatform) bool
	// Reconcile ensures the component's objects and reports one Status per
	// thing it owns. On a Degraded error it still returns the statuses
	// gathered so far, so the resource's status stays truthful.
	Reconcile(ctx context.Context, p *platformv1alpha1.SkquadPlatform) ([]Status, error)
	// Remove tears the component down when Enabled is false.
	Remove(ctx context.Context, p *platformv1alpha1.SkquadPlatform) error
}

// Degraded is an error a Component returns when retrying cannot help and a
// human must act: the controller surfaces Reason and Message on the resource
// instead of requeueing.
type Degraded struct {
	Reason, Message string
}

func (d *Degraded) Error() string {
	return d.Reason + ": " + d.Message
}
