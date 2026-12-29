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
	"sync"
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
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/apiserver"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/browserservice"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/httpproxy"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/k8smcp"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/llmgateway"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/postgres"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/skquadoperator"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/terminalservice"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/toolplane"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/webconsole"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const requeueWhilePending = 10 * time.Second

type SkquadPlatformReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder

	// FenceVerdict replaces the question to the live tool gateway in tests.
	FenceVerdict func(context.Context, *platformv1alpha1.SkquadPlatform) (toolplane.Verdict, error)
	Now          func() time.Time

	unblockedMu   sync.Mutex
	unblockedRuns map[types.UID]unblocked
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
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch;update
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

// phaseEntry is one component and the label its errors carry, matching the
// wording the phases used before components became packages.
type phaseEntry struct {
	label string
	c     components.Component
}

type phase struct {
	name    string
	entries []phaseEntry
}

// phases is the install order: each phase is applied only once every phase
// before it reports ready.
func (r *SkquadPlatformReconciler) phases() []phase {
	rt := components.Runtime{Client: r.Client, Scheme: r.Scheme}
	return []phase{
		{platformv1alpha1.PhaseDatabase, []phaseEntry{
			{"database phase", postgres.New(rt)},
		}},
		{platformv1alpha1.PhaseControl, []phaseEntry{
			{"llm gateway", llmgateway.New(rt)},
			{"api server", apiserver.New(rt)},
		}},
		{platformv1alpha1.PhaseToolPlane, []phaseEntry{
			{"tool plane", toolplane.New(rt)},
		}},
		{platformv1alpha1.PhaseInterface, []phaseEntry{
			{"interface phase", webconsole.NewEmbedder(rt)},
			{"interface phase", webconsole.NewConsole(rt)},
		}},
		{platformv1alpha1.PhaseExtras, []phaseEntry{
			{"extras phase", skquadoperator.New(rt)},
			{"extras phase: http proxy", httpproxy.New(rt)},
			{"extras phase: browser service", browserservice.New(rt)},
			{"extras phase: terminal service", terminalservice.New(rt)},
			{"extras phase: k8s mcp", k8smcp.New(rt)},
		}},
	}
}

func (r *SkquadPlatformReconciler) reconcilePhases(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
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

	if err := r.keepWithoutToolGateway(ctx, &plat); err != nil {
		return ctrl.Result{}, err
	}

	status := &statusBuilder{}

	for _, ph := range r.phases() {
		if ph.name == platformv1alpha1.PhaseToolPlane {
			if err := r.checkNetwork(ctx, &plat); err != nil {
				return ctrl.Result{}, fmt.Errorf("network check: %w", err)
			}
		}
		phaseReady := true
		for _, entry := range ph.entries {
			if !entry.c.Enabled(&plat) {
				if err := entry.c.Remove(ctx, &plat); err != nil {
					return ctrl.Result{}, fmt.Errorf("%s: %w", entry.label, err)
				}
				continue
			}
			statuses, err := entry.c.Reconcile(ctx, &plat)
			var deg *components.Degraded
			if errors.As(err, &deg) {
				status.addAll(statuses)
				return r.degraded(ctx, &plat, status, ph.name, deg.Reason, deg.Message)
			}
			if err != nil {
				return ctrl.Result{}, fmt.Errorf("%s: %w", entry.label, err)
			}
			status.addAll(statuses)
			for _, s := range statuses {
				phaseReady = phaseReady && s.Ready
			}
		}
		if !phaseReady {
			return r.waitAt(ctx, &plat, status, ph.name)
		}
	}

	return r.finish(ctx, &plat, status, platformv1alpha1.PhaseReady)
}

const clusterScopedFinalizer = "platform.skquad.ai/cluster-scoped-rbac"

func (r *SkquadPlatformReconciler) finalize(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(p, clusterScopedFinalizer) {
		return ctrl.Result{}, nil
	}
	rt := components.Runtime{Client: r.Client, Scheme: r.Scheme}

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
		if err := components.DeleteQuarantineNamespace(ctx, rt, ns); err != nil {
			return ctrl.Result{}, err
		}
	}

	never := func(string) bool { return false }
	if err := k8smcp.CleanStaleRBAC(ctx, rt, p, platform.K8sMcpReaderName(p), never); err != nil {
		return ctrl.Result{}, err
	}
	if err := k8smcp.CleanStaleRBAC(ctx, rt, p, platform.K8sMcpArgoRoleName(p), never); err != nil {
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
		role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: skquadoperator.AgentWorkspaceExecRole}}
		if err := client.IgnoreNotFound(r.Delete(ctx, role)); err != nil {
			return ctrl.Result{}, err
		}
	}

	controllerutil.RemoveFinalizer(p, clusterScopedFinalizer)
	return ctrl.Result{}, r.Update(ctx, p)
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
		if !platform.NetworkIsolated(p) {
			meta.Message += ", without network isolation"
		}
	}
	progress := metav1.Condition{
		Type:               platformv1alpha1.ConditionDegraded,
		Status:             metav1.ConditionFalse,
		Reason:             "AllComponentsReady",
		Message:            "every component reports ready",
		ObservedGeneration: p.Generation,
	}
	if !converged {
		progress.Reason = "WaitingForComponents"
		progress.Message = "not degraded: " + status.waitingOn()
		meta.Message += "; " + status.waitingOn()
	}
	setCondition(&p.Status.Conditions, meta)
	setCondition(&p.Status.Conditions, progress)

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

func (s *statusBuilder) addAll(statuses []components.Status) {
	for _, st := range statuses {
		s.add(st.Name, st.Ready)
	}
}

func (s *statusBuilder) waitingOn() string {
	var names []string
	for _, c := range s.components {
		if !c.Ready {
			names = append(names, c.Name)
		}
	}
	if len(names) == 0 {
		return "waiting for the next phase to start"
	}
	return "waiting for " + strings.Join(names, ", ")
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
