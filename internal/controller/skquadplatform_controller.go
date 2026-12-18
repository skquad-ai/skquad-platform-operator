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
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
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
// +kubebuilder:rbac:groups="",resources=services;secrets;serviceaccounts;configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings;clusterroles;clusterrolebindings,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=policy,resources=poddisruptionbudgets,verbs=get;list;watch;create;update;patch;delete

// Kubernetes refuses to let a controller grant rights it does not itself
// hold, so the operator has to carry every rule it writes into the
// api-server's and the skquad operator's RBAC. These markers are that, and
// nothing here is used by the operator's own code. RBAC escalation tests
// hold them to the rules actually granted; do not prune them by eye.
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;delete
// +kubebuilder:rbac:groups="",resources=pods/exec,verbs=get;create
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=nodes,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=patch
// +kubebuilder:rbac:groups=skquad.io,resources=squads;agents,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=skquad.io,resources=squads/status;agents/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=authentication.k8s.io,resources=tokenreviews,verbs=create
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=clusterroles,resourceNames=skquad-api-agent-workspace-exec,verbs=bind

// Reconcile drives the platform towards its spec one phase at a time. It is
// level-triggered: every pass applies everything the dependency order
// allows, records what is ready, and requeues until the whole platform
// converges. It never blocks waiting for a component.
// Reconcile drives the platform towards its spec, one phase at a time.
//
// It wraps reconcilePhases only to absorb write conflicts. Every phase
// reads an object and writes it back, and during an install those objects
// are changing under us constantly -- pods arriving, status moving -- so a
// conflict is the normal cost of that pattern, not a fault. Reconciliation
// is level-triggered: the next pass reads fresh and reaches the same
// conclusion. Surfacing them would log a healthy install at ERROR and
// train whoever reads these logs to ignore the level that matters.
func (r *SkquadPlatformReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := r.reconcilePhases(ctx, req)
	if apierrors.IsConflict(err) {
		logf.FromContext(ctx).V(1).Info("retrying after write conflict", "error", err.Error())
		return ctrl.Result{RequeueAfter: requeueWhilePending}, nil
	}
	if err != nil {
		if reportErr := r.reportPhaseError(ctx, req.NamespacedName, err); reportErr != nil {
			logf.FromContext(ctx).V(1).Info("could not record the phase failure",
				"error", reportErr.Error())
		}
	}
	return res, err
}

// reportPhaseError records a failed phase on the resource itself.
//
// A phase that fails returns before the status is written, so without this
// the status keeps reporting the last pass that got that far -- an install
// stuck on an RBAC refusal in Extras went on claiming to be in Interface,
// and anyone watching saw a platform still making progress. The phase is
// left alone: it is still the furthest point reached. Only the Ready
// condition changes, to carry the reason.
func (r *SkquadPlatformReconciler) reportPhaseError(
	ctx context.Context, key types.NamespacedName, cause error,
) error {
	var p platformv1alpha1.SkquadPlatform
	if err := r.Get(ctx, key, &p); err != nil {
		return client.IgnoreNotFound(err)
	}
	setCondition(&p.Status.Conditions, metav1.Condition{
		Type:               platformv1alpha1.ConditionReady,
		Status:             metav1.ConditionFalse,
		Reason:             "PhaseFailed",
		Message:            cause.Error(),
		ObservedGeneration: p.Generation,
	})
	// Best effort: the phase error is what matters, and a conflict here
	// just means another pass is already writing.
	return client.IgnoreNotFound(r.Status().Update(ctx, &p))
}

func (r *SkquadPlatformReconciler) reconcilePhases(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var platform platformv1alpha1.SkquadPlatform
	if err := r.Get(ctx, req.NamespacedName, &platform); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !platform.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &platform)
	}
	if !controllerutil.ContainsFinalizer(&platform, clusterScopedFinalizer) {
		controllerutil.AddFinalizer(&platform, clusterScopedFinalizer)
		if err := r.Update(ctx, &platform); err != nil {
			return ctrl.Result{}, err
		}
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

	// Phase ControlPlane. The gateway and the api-server both depend only
	// on the database, so they are applied together rather than in series:
	// neither reads the other during startup, and serialising them would
	// double the time to a usable platform for no gain.
	gatewayReady, err := r.reconcileLlmGateway(ctx, &platform)
	if errors.Is(err, ErrOrphanedGatewayCredentials) {
		log.Info("refusing to reconcile", "reason", "orphaned gateway credentials")
		status.add(ComponentLlmGateway, false)
		return r.degraded(ctx, &platform, status,
			"OrphanedGatewayCredentials",
			fmt.Sprintf("the database volume exists but Secret %s, holding the LiteLLM master key, does not. "+
				"That key encrypts the provider credentials stored in the database, so a new one would leave "+
				"them unreadable. Restore that Secret, or delete the volume to start a new database.",
				llmGatewaySecretName(&platform)))
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("llm gateway: %w", err)
	}
	status.add(ComponentLlmGateway, gatewayReady)

	apiReady, err := r.reconcileApiServer(ctx, &platform)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("api server: %w", err)
	}
	status.add(ComponentApiServer, apiReady)

	if !gatewayReady || !apiReady {
		log.Info("waiting for control plane", "phase", platformv1alpha1.PhaseControl)
		return r.finish(ctx, &platform, status, platformv1alpha1.PhaseControl)
	}

	// Phase ToolPlane. The gateway's readiness is a fail-closed launch
	// gate: /readyz stays 503 until it can reach the control plane's policy
	// path and its boundary probe confirms the egress fence. So the
	// operator adds no fence check of its own -- this Deployment reporting
	// Ready already means the canary dial was blocked.
	toolReady, canaryReady, err := r.reconcileToolPlane(ctx, &platform)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("tool plane: %w", err)
	}
	status.add(ComponentFenceCanary, canaryReady)
	status.add(ComponentToolGateway, toolReady)

	if !toolReady || !canaryReady {
		log.Info("waiting for tool plane", "phase", platformv1alpha1.PhaseToolPlane)
		return r.finish(ctx, &platform, status, platformv1alpha1.PhaseToolPlane)
	}

	// Phase Interface. The console and the embedder are both optional, and
	// nothing downstream reads from them, so a platform whose profile
	// leaves them out passes straight through.
	interfaceReady, err := r.reconcileInterface(ctx, &platform, status)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("interface phase: %w", err)
	}
	if !interfaceReady {
		log.Info("waiting for interface", "phase", platformv1alpha1.PhaseInterface)
		return r.finish(ctx, &platform, status, platformv1alpha1.PhaseInterface)
	}

	// Phase Extras. The skquad operator goes last because nothing else
	// waits on it: it turns Squad and Agent CRs into workloads, and those
	// only exist once somebody uses the platform.
	operatorReady, err := r.reconcileSkquadOperator(ctx, &platform)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("extras phase: %w", err)
	}
	status.add(ComponentOperator, operatorReady)

	if !operatorReady {
		log.Info("waiting for extras", "phase", platformv1alpha1.PhaseExtras)
		return r.finish(ctx, &platform, status, platformv1alpha1.PhaseExtras)
	}

	return r.finish(ctx, &platform, status, platformv1alpha1.PhaseReady)
}

// clusterScopedFinalizer guards the objects that garbage collection cannot
// reach. Everything else this operator creates is namespaced and owned by
// the platform, so it goes when the platform goes.
const clusterScopedFinalizer = "platform.skquad.ai/cluster-scoped-rbac"

// finalize removes the cluster-scoped RBAC the api-server needed. A
// ClusterRoleBinding left naming a deleted ServiceAccount is not merely
// untidy: it starts granting again the moment a ServiceAccount of that name
// reappears in that namespace.
func (r *SkquadPlatformReconciler) finalize(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(p, clusterScopedFinalizer) {
		return ctrl.Result{}, nil
	}

	// Every cluster-scoped name this platform created, except the shared
	// agent-workspace role: that one has a fixed name because the skquad
	// operator binds it by name, so a second platform in this cluster is
	// using the same object. It carries no subjects, so leaving it grants
	// nobody anything; the bindings that do grant are namespaced and go
	// with the namespaces the operator made.
	for _, name := range []string{apiServerTokenReviewName(p), skquadOperatorClusterRoleName(p)} {
		binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if err := client.IgnoreNotFound(r.Delete(ctx, binding)); err != nil {
			return ctrl.Result{}, err
		}
		role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if err := client.IgnoreNotFound(r.Delete(ctx, role)); err != nil {
			return ctrl.Result{}, err
		}
	}

	controllerutil.RemoveFinalizer(p, clusterScopedFinalizer)
	return ctrl.Result{}, r.Update(ctx, p)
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

	// A conflict here is absorbed by Reconcile, which requeues.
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

func replicasOr(replicas *int32, fallback int32) *int32 {
	if replicas == nil {
		return ptrTo(fallback)
	}
	return replicas
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func orDefaultInt32(value, fallback int32) int32 {
	if value == 0 {
		return fallback
	}
	return value
}

func joinCIDRs(cidrs []string) string {
	return strings.Join(cidrs, ",")
}

// httpProbe hits a path on the container's named http port. Probing by name
// keeps the probe correct if the port number ever moves.
func httpProbe(path string) corev1.ProbeHandler {
	return corev1.ProbeHandler{
		HTTPGet: &corev1.HTTPGetAction{
			Path: path,
			Port: intstr.FromString("http"),
		},
	}
}

// deploymentReady reports whether the Deployment is serving the spec we
// just applied, not an older one: ObservedGeneration rules out status left
// over from before the update, and UpdatedReplicas rules out a rollout that
// has not started.
// deploymentReadyByKey reads a Deployment and says whether it is ready.
//
// A reconcile writes the Deployment through the API server and then reads
// it back from an informer cache, so on a fresh install the read can land
// before the cache has seen the create. NotFound there means "not ready
// yet", not a failure: the object was just written, and the next reconcile
// sees it. Returning an error instead would log a normal install at ERROR.
// A Deployment that really has gone is also not ready, and the next pass
// recreates it, so the two cases need no telling apart here.
func deploymentReadyByKey(ctx context.Context, c client.Client, key types.NamespacedName) (bool, error) {
	var live appsv1.Deployment
	if err := c.Get(ctx, key, &live); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return deploymentReady(&live), nil
}

// statefulSetReadyByKey is deploymentReadyByKey for the bundled database,
// and treats an absent StatefulSet the same way and for the same reason.
func statefulSetReadyByKey(ctx context.Context, c client.Client, key types.NamespacedName) (bool, error) {
	var live appsv1.StatefulSet
	if err := c.Get(ctx, key, &live); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return live.Status.ReadyReplicas >= 1, nil
}

func deploymentReady(d *appsv1.Deployment) bool {
	if d.Status.ObservedGeneration < d.Generation {
		return false
	}
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	return d.Status.UpdatedReplicas >= want && d.Status.ReadyReplicas >= want
}

// httpProbeOn hits a path on a named port other than "http".
func httpProbeOn(path, port string) corev1.ProbeHandler {
	return corev1.ProbeHandler{
		HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromString(port)},
	}
}

func resourceQuantity(s string) resource.Quantity {
	return resource.MustParse(s)
}

func keyOr(key, fallback string) string {
	if key == "" {
		return fallback
	}
	return key
}

// optionalSecretEnv reads a key that may not exist. The pod still starts
// without it, which is what lets a platform leave a feature switched off
// without creating the Secret the feature would need.
func optionalSecretEnv(name, secretName, key string) corev1.EnvVar {
	env := secretEnv(name, secretName, key)
	env.ValueFrom.SecretKeyRef.Optional = ptrTo(true)
	return env
}

// SetupWithManager sets up the controller with the Manager.
func (r *SkquadPlatformReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&platformv1alpha1.SkquadPlatform{}).
		Owns(&appsv1.StatefulSet{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Secret{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&rbacv1.Role{}).
		Owns(&rbacv1.RoleBinding{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Owns(&policyv1.PodDisruptionBudget{}).
		Named("skquadplatform").
		Complete(r)
}
