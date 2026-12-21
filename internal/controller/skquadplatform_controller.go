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
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const requeueWhilePending = 10 * time.Second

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
// +kubebuilder:rbac:groups="",resources=resourcequotas,verbs=get;create;update;patch;delete
// +kubebuilder:rbac:groups=policy,resources=poddisruptionbudgets,verbs=get;list;watch;create;update;patch;delete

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
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=clusterroles,verbs=bind
// +kubebuilder:rbac:groups=autoscaling,resources=horizontalpodautoscalers,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods/log,verbs=get
// +kubebuilder:rbac:groups="",resources=events,verbs=get;list
// +kubebuilder:rbac:groups=argoproj.io,resources=applications,verbs=get;list;patch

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
	return client.IgnoreNotFound(r.Status().Update(ctx, &p))
}

func (r *SkquadPlatformReconciler) reconcilePhases(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var plat platformv1alpha1.SkquadPlatform
	if err := r.Get(ctx, req.NamespacedName, &plat); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !plat.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &plat)
	}
	if !controllerutil.ContainsFinalizer(&plat, clusterScopedFinalizer) {
		controllerutil.AddFinalizer(&plat, clusterScopedFinalizer)
		if err := r.Update(ctx, &plat); err != nil {
			return ctrl.Result{}, err
		}
	}

	status := &statusBuilder{}

	dbReady, err := r.reconcileDatabase(ctx, &plat)
	if errors.Is(err, ErrOrphanedPostgresVolume) {
		log.Info("refusing to reconcile", "reason", "orphaned postgres volume")
		status.add(platform.ComponentPostgres, false)
		return r.degraded(ctx, &plat, status, platformv1alpha1.PhaseDatabase,
			"OrphanedDatabaseVolume",
			fmt.Sprintf("the volume data-%s-0 exists but Secret %s, which held its password, does not. "+
				"Postgres stores only a hash, so the password cannot be recovered. "+
				"Restore that Secret to keep the data, or delete the volume to start a new database.",
				platform.PostgresName(&plat), platform.PostgresSecretName(&plat)))
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("database phase: %w", err)
	}
	status.add(platform.ComponentPostgres, dbReady)

	if !dbReady {
		return r.waitAt(ctx, &plat, status, platformv1alpha1.PhaseDatabase)
	}

	gatewayReady, err := r.reconcileLlmGateway(ctx, &plat)
	if errors.Is(err, ErrOrphanedGatewayCredentials) {
		log.Info("refusing to reconcile", "reason", "orphaned gateway credentials")
		status.add(platform.ComponentLlmGateway, false)
		return r.degraded(ctx, &plat, status, platformv1alpha1.PhaseControl,
			"OrphanedGatewayCredentials",
			fmt.Sprintf("the database volume exists but Secret %s, holding the LiteLLM master key, does not. "+
				"That key encrypts the provider credentials stored in the database, so a new one would leave "+
				"them unreadable. Restore that Secret, or delete the volume to start a new database.",
				platform.LlmGatewaySecretName(&plat)))
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("llm gateway: %w", err)
	}
	status.add(platform.ComponentLlmGateway, gatewayReady)

	apiReady, err := r.reconcileApiServer(ctx, &plat)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("api server: %w", err)
	}
	status.add(platform.ComponentApiServer, apiReady)

	if !gatewayReady || !apiReady {
		return r.waitAt(ctx, &plat, status, platformv1alpha1.PhaseControl)
	}

	if platform.ToolPlaneEnabled(&plat) {
		toolReady, canaryReady, err := r.reconcileToolPlane(ctx, &plat)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("tool plane: %w", err)
		}
		status.add(platform.ComponentFenceCanary, canaryReady)
		status.add(platform.ComponentToolGateway, toolReady)

		if !toolReady || !canaryReady {
			if msg := r.canaryStuck(ctx, &plat, canaryReady); msg != "" {
				return r.degraded(ctx, &plat, status, platformv1alpha1.PhaseToolPlane,
					"FenceCanaryNotPassing", msg)
			}
			return r.waitAt(ctx, &plat, status, platformv1alpha1.PhaseToolPlane)
		}
	} else if err := r.removeToolPlane(ctx, &plat); err != nil {
		return ctrl.Result{}, fmt.Errorf("tool plane: %w", err)
	}

	interfaceReady, err := r.reconcileInterface(ctx, &plat, status)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("interface phase: %w", err)
	}
	if !interfaceReady {
		return r.waitAt(ctx, &plat, status, platformv1alpha1.PhaseInterface)
	}

	operatorReady, err := r.reconcileSkquadOperator(ctx, &plat)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("extras phase: %w", err)
	}
	status.add(platform.ComponentOperator, operatorReady)

	extrasReady, err := r.reconcileExtras(ctx, &plat, status)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("extras phase: %w", err)
	}

	if !operatorReady || !extrasReady {
		return r.waitAt(ctx, &plat, status, platformv1alpha1.PhaseExtras)
	}

	return r.finish(ctx, &plat, status, platformv1alpha1.PhaseReady)
}

func (r *SkquadPlatformReconciler) reconcileExtras(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform, status *statusBuilder,
) (bool, error) {
	ready := true

	if platform.HTTPProxyEnabled(p) {
		proxyReady, err := r.reconcileHTTPProxy(ctx, p)
		if err != nil {
			return false, fmt.Errorf("http proxy: %w", err)
		}
		status.add(platform.ComponentHTTPProxy, proxyReady)
		ready = ready && proxyReady
	} else if err := r.removeHTTPProxy(ctx, p); err != nil {
		return false, fmt.Errorf("http proxy: %w", err)
	}

	if platform.BrowserServiceEnabled(p) {
		browserReady, err := r.reconcileBrowserService(ctx, p)
		if err != nil {
			return false, fmt.Errorf("browser service: %w", err)
		}
		status.add(platform.ComponentBrowserService, browserReady)
		ready = ready && browserReady
	} else if err := r.removeBrowserService(ctx, p); err != nil {
		return false, fmt.Errorf("browser service: %w", err)
	}

	if platform.TerminalServiceEnabled(p) {
		terminalReady, err := r.reconcileTerminalService(ctx, p)
		if err != nil {
			return false, fmt.Errorf("terminal service: %w", err)
		}
		status.add(platform.ComponentTerminalService, terminalReady)
		ready = ready && terminalReady
	} else if err := r.removeTerminalService(ctx, p); err != nil {
		return false, fmt.Errorf("terminal service: %w", err)
	}

	if platform.K8sMcpEnabled(p) {
		mcpReady, err := r.reconcileK8sMcp(ctx, p)
		if err != nil {
			return false, fmt.Errorf("k8s mcp: %w", err)
		}
		status.add(platform.ComponentK8sMcp, mcpReady)
		ready = ready && mcpReady
	} else if err := r.removeK8sMcp(ctx, p); err != nil {
		return false, fmt.Errorf("k8s mcp: %w", err)
	}

	return ready, nil
}

const clusterScopedFinalizer = "platform.skquad.ai/cluster-scoped-rbac"

func (r *SkquadPlatformReconciler) finalize(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(p, clusterScopedFinalizer) {
		return ctrl.Result{}, nil
	}

	for _, name := range []string{platform.ApiServerTokenReviewName(p), platform.SkquadOperatorClusterRoleName(p), platform.HTTPProxyCallersName(p)} {
		binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if err := client.IgnoreNotFound(r.Delete(ctx, binding)); err != nil {
			return ctrl.Result{}, err
		}
		role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if err := client.IgnoreNotFound(r.Delete(ctx, role)); err != nil {
			return ctrl.Result{}, err
		}
	}
	browserRole := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: platform.SquadBrowserClusterRoleName(p)}}
	if err := client.IgnoreNotFound(r.Delete(ctx, browserRole)); err != nil {
		return ctrl.Result{}, err
	}

	for _, ns := range []string{platform.BrowserNamespaceName(p), platform.EgressNamespaceName(p), platform.TerminalNamespaceName(p)} {
		if err := r.deleteQuarantineNamespace(ctx, ns); err != nil {
			return ctrl.Result{}, err
		}
	}

	never := func(string) bool { return false }
	if err := r.cleanStaleK8sMcpRBAC(ctx, p, platform.K8sMcpReaderName(p), never); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.cleanStaleK8sMcpRBAC(ctx, p, platform.K8sMcpArgoRoleName(p), never); err != nil {
		return ctrl.Result{}, err
	}

	var platforms platformv1alpha1.SkquadPlatformList
	if err := r.List(ctx, &platforms); err != nil {
		return ctrl.Result{}, err
	}
	last := true
	for _, other := range platforms.Items {
		if other.UID != p.UID {
			last = false
			break
		}
	}
	if last {
		role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: agentWorkspaceExecRole}}
		if err := client.IgnoreNotFound(r.Delete(ctx, role)); err != nil {
			return ctrl.Result{}, err
		}
	}

	controllerutil.RemoveFinalizer(p, clusterScopedFinalizer)
	return ctrl.Result{}, r.Update(ctx, p)
}

func (r *SkquadPlatformReconciler) reconcileDatabase(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if p.Spec.Database.Mode == platformv1alpha1.DatabaseExternal {
		return r.externalDatabaseReady(ctx, p)
	}
	return r.reconcileBundledPostgres(ctx, p)
}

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

func (r *SkquadPlatformReconciler) waitAt(
	ctx context.Context,
	p *platformv1alpha1.SkquadPlatform,
	status *statusBuilder,
	phase string,
) (ctrl.Result, error) {
	logf.FromContext(ctx).Info("waiting for phase to converge", "phase", phase)
	return r.finish(ctx, p, status, phase)
}

var canaryPatience = 10 * time.Minute

func (r *SkquadPlatformReconciler) canaryStuck(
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
	if waited < canaryPatience {
		return ""
	}
	return fmt.Sprintf("the fence canary has not passed in %s. It passes only once the egress "+
		"NetworkPolicy provably blocks traffic, so either its pods are not running, or the CNI "+
		"does not enforce NetworkPolicy — kind's and minikube's defaults do not. Without "+
		"enforcement the tool gateway stays unready: install an enforcing CNI, or use the "+
		"minimal profile, which has no tool plane.", waited)
}

func (r *SkquadPlatformReconciler) degraded(
	ctx context.Context,
	p *platformv1alpha1.SkquadPlatform,
	status *statusBuilder,
	phase string,
	reason, message string,
) (ctrl.Result, error) {
	p.Status.Phase = phase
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

type statusBuilder struct {
	components []platformv1alpha1.ComponentState
	ready      int
}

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

func replicasOrOne(replicas *int32) *int32 {
	if replicas == nil {
		return ptrTo(int32(1))
	}
	return replicas
}

func httpProbe(path, port string) corev1.ProbeHandler {
	return corev1.ProbeHandler{
		HTTPGet: &corev1.HTTPGetAction{
			Path: path,
			Port: intstr.FromString(port),
		},
	}
}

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

func (r *SkquadPlatformReconciler) ensureServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform, name, component string,
) error {
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		sa.Labels = platform.LabelsFor(p, component)
		return controllerutil.SetControllerReference(p, sa, r.Scheme)
	})
	return err
}

func optionalSecretEnv(name, secretName, key string) corev1.EnvVar {
	env := secretEnv(name, secretName, key)
	env.ValueFrom.SecretKeyRef.Optional = ptrTo(true)
	return env
}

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
