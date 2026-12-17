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
	"context"
	"errors"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// requeueWhilePending is how long to wait before looking again at a
// component that is still coming up. Reconciliation is level-triggered:
// nothing blocks in-line waiting for readiness.
const requeueWhilePending = 10 * time.Second

// SkquadPlatformReconciler reconciles a SkquadPlatform object.
type SkquadPlatformReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=platform.skquad.ai,resources=skquadplatforms,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=platform.skquad.ai,resources=skquadplatforms/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=platform.skquad.ai,resources=skquadplatforms/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments;statefulsets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services;secrets;serviceaccounts,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch

// Reconcile drives the platform towards its spec one phase at a time. It is
// level-triggered: every pass applies everything the dependency order
// allows, records what is ready, and requeues until the whole platform
// converges. It never blocks waiting for a component.
func (r *SkquadPlatformReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var platform platformv1alpha1.SkquadPlatform
	if err := r.Get(ctx, req.NamespacedName, &platform); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	status := newStatusBuilder()

	// Phase Database. The api-server and llm-gateway both run migrations
	// during construction and exit when the database is unreachable, so
	// everything downstream waits on this. The wait is to keep the logs
	// readable, not for correctness: they would crash-loop into place.
	dbReady, err := r.reconcileDatabase(ctx, &platform)
	if errors.Is(err, ErrOrphanedPostgresVolume) {
		// Not retryable by waiting: a human has to decide between the data
		// and a clean start. Say which, and stop making noise about it.
		log.Info("refusing to reconcile", "reason", "orphaned postgres volume")
		status.add(ComponentPostgres, false)
		return r.degraded(ctx, &platform, status,
			"OrphanedDatabaseVolume",
			fmt.Sprintf("the volume data-%s-0 exists but Secret %s, which held its password, does not. "+
				"Postgres stores only a hash, so the password cannot be recovered. "+
				"Restore that Secret to keep the data, or delete the volume to start a new database.",
				postgresName(&platform), postgresSecretName(&platform)))
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("database phase: %w", err)
	}
	status.add(ComponentPostgres, dbReady)

	if !dbReady {
		log.Info("waiting for database", "phase", platformv1alpha1.PhaseDatabase)
		return r.finish(ctx, &platform, status, platformv1alpha1.PhaseDatabase)
	}

	// Phase ControlPlane and everything after it are not implemented yet.
	// The platform reports the phase it has reached rather than claiming a
	// readiness it has not earned.
	return r.finish(ctx, &platform, status, platformv1alpha1.PhaseControl)
}

// reconcileDatabase brings up the bundled Postgres, or checks that the
// external one has been given to us, and says whether it is usable.
func (r *SkquadPlatformReconciler) reconcileDatabase(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if p.Spec.Database.Mode == platformv1alpha1.DatabaseExternal {
		return r.externalDatabaseReady(ctx, p)
	}
	return r.reconcileBundledPostgres(ctx, p)
}

// finish writes status and decides whether to come back. A platform that
// has not converged is requeued; a converged one is left alone until
// something it owns changes.
func (r *SkquadPlatformReconciler) finish(
	ctx context.Context,
	p *platformv1alpha1.SkquadPlatform,
	status *statusBuilder,
	phase string,
) (ctrl.Result, error) {
	converged := phase == platformv1alpha1.PhaseReady

	p.Status.Phase = phase
	p.Status.Components = status.components
	p.Status.ComponentsReady = status.summary()
	p.Status.ObservedGeneration = p.Generation
	meta := metav1.Condition{
		Type:               platformv1alpha1.ConditionReady,
		Status:             metav1.ConditionFalse,
		Reason:             "PhaseIncomplete",
		Message:            fmt.Sprintf("platform is in phase %s (%s components ready)", phase, status.summary()),
		ObservedGeneration: p.Generation,
	}
	if converged {
		meta.Status = metav1.ConditionTrue
		meta.Reason = "AllComponentsReady"
		meta.Message = "every component reports ready"
	}
	setCondition(&p.Status.Conditions, meta)
	// Reaching here means the platform is reconciling normally, so any
	// earlier Degraded state no longer holds.
	setCondition(&p.Status.Conditions, metav1.Condition{
		Type:               platformv1alpha1.ConditionDegraded,
		Status:             metav1.ConditionFalse,
		Reason:             "Reconciling",
		Message:            "no blocking condition",
		ObservedGeneration: p.Generation,
	})

	if err := r.Status().Update(ctx, p); err != nil {
		return ctrl.Result{}, err
	}
	if converged {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: requeueWhilePending}, nil
}

// degraded records a state the operator will not reconcile its way out of
// and stops requeuing. Something has to change in the cluster first, and
// retrying on a timer would only bury the message in repeated logs.
func (r *SkquadPlatformReconciler) degraded(
	ctx context.Context,
	p *platformv1alpha1.SkquadPlatform,
	status *statusBuilder,
	reason, message string,
) (ctrl.Result, error) {
	p.Status.Phase = platformv1alpha1.PhaseDatabase
	p.Status.Components = status.components
	p.Status.ComponentsReady = status.summary()
	p.Status.ObservedGeneration = p.Generation
	setCondition(&p.Status.Conditions, metav1.Condition{
		Type:               platformv1alpha1.ConditionDegraded,
		Status:             metav1.ConditionTrue,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: p.Generation,
	})
	setCondition(&p.Status.Conditions, metav1.Condition{
		Type:               platformv1alpha1.ConditionReady,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: p.Generation,
	})
	return ctrl.Result{}, r.Status().Update(ctx, p)
}

// statusBuilder collects per-component readiness as the phases run.
type statusBuilder struct {
	components []platformv1alpha1.ComponentState
	ready      int
}

func newStatusBuilder() *statusBuilder { return &statusBuilder{} }

func (s *statusBuilder) add(name string, ready bool) {
	if ready {
		s.ready++
	}
	s.components = append(s.components, platformv1alpha1.ComponentState{
		Name:  name,
		Ready: ready,
	})
}

func (s *statusBuilder) summary() string {
	return fmt.Sprintf("%d/%d", s.ready, len(s.components))
}

// setCondition replaces the condition of the same type, keeping
// LastTransitionTime when the status itself has not changed.
func setCondition(conditions *[]metav1.Condition, next metav1.Condition) {
	next.LastTransitionTime = metav1.Now()
	for i, existing := range *conditions {
		if existing.Type != next.Type {
			continue
		}
		if existing.Status == next.Status {
			next.LastTransitionTime = existing.LastTransitionTime
		}
		(*conditions)[i] = next
		return
	}
	*conditions = append(*conditions, next)
}

func ptrTo[T any](v T) *T { return &v }

func intstrFromInt(i int32) intstr.IntOrString {
	return intstr.FromInt32(i)
}

// SetupWithManager sets up the controller with the Manager.
func (r *SkquadPlatformReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&platformv1alpha1.SkquadPlatform{}).
		Owns(&appsv1.StatefulSet{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Secret{}).
		Named("skquadplatform").
		Complete(r)
}
