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
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/toolplane"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const (
	reasonBlocked    = "TrafficBlocked"
	reasonNotBlocked = "TrafficNotBlocked"
	reasonDisabled   = "DisabledBySpec"
	reasonWaiting    = "NotConfirmed"

	isolationOff = "skquad runs without network isolation: agents, tools, the browser and the " +
		"terminal can reach each other and the rest of the cluster. Use it for development only."

	// A cluster counts as not enforcing NetworkPolicy only when the gateway
	// got through every time over this long, asked at least this often.
	unblockedFor   = 3 * time.Minute
	unblockedTimes = 10
	unblockedGap   = 5 * time.Second
	unblockedLapse = time.Minute
)

type unblocked struct {
	first, last time.Time
	times       int
}

// stillUnblocked counts the answers in a row that got through. It lives in
// memory, so an operator restart starts the count again.
func (r *SkquadPlatformReconciler) stillUnblocked(id types.UID, through bool) bool {
	r.unblockedMu.Lock()
	defer r.unblockedMu.Unlock()
	if !through {
		delete(r.unblockedRuns, id)
		return false
	}
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	run, ok := r.unblockedRuns[id]
	if !ok || now.Sub(run.last) > unblockedLapse {
		run = unblocked{first: now}
	}
	if run.times == 0 || now.Sub(run.last) >= unblockedGap {
		run.last = now
		run.times++
	}
	if r.unblockedRuns == nil {
		r.unblockedRuns = map[types.UID]unblocked{}
	}
	r.unblockedRuns[id] = run
	return run.times >= unblockedTimes && now.Sub(run.first) >= unblockedFor
}

func reported(p *platformv1alpha1.SkquadPlatform, name string) (listed, ready bool) {
	for _, c := range p.Status.Components {
		if c.Name == name {
			return true, c.Ready
		}
	}
	return false, false
}

// keepWithoutToolGateway spares a minimal platform that an older operator
// finished without a tool gateway from gaining one on upgrade.
func (r *SkquadPlatformReconciler) keepWithoutToolGateway(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if meta.FindStatusCondition(p.Status.Conditions, platformv1alpha1.ConditionNetworkPolicyEnforced) != nil ||
		p.Spec.Profile != platformv1alpha1.ProfileMinimal || p.Spec.Components.ToolGateway.Enabled != nil ||
		meta.IsStatusConditionTrue(p.Status.Conditions, platformv1alpha1.ConditionToolGatewayLeftOut) {
		return nil
	}
	finished, _ := reported(p, platform.ComponentOperator)
	gateway, _ := reported(p, platform.ComponentToolGateway)
	if !finished || gateway {
		return nil
	}
	setCondition(&p.Status.Conditions, metav1.Condition{
		Type: platformv1alpha1.ConditionToolGatewayLeftOut, Status: metav1.ConditionTrue,
		Reason: "ExistingMinimalPlatform", ObservedGeneration: p.Generation,
		Message: "this platform was installed before the minimal profile included the tool gateway. To add it, " +
			"set spec.components.toolGateway.enabled to true, and clusterCIDRs to this cluster's ranges.",
	})
	return r.Status().Update(ctx, p)
}

// checkNetwork records whether policies work. An answer stands for good: a
// later failure must never give up isolation, and a gateway that no longer
// probes cannot answer again.
func (r *SkquadPlatformReconciler) checkNetwork(ctx context.Context, p *platformv1alpha1.SkquadPlatform) error {
	current := meta.FindStatusCondition(p.Status.Conditions, platformv1alpha1.ConditionNetworkPolicyEnforced)
	next, err := r.networkCondition(ctx, p, current)
	if err != nil {
		return err
	}
	if current != nil && current.Reason == next.Reason && current.Message == next.Message {
		return nil
	}
	next.Type = platformv1alpha1.ConditionNetworkPolicyEnforced
	next.ObservedGeneration = p.Generation
	setCondition(&p.Status.Conditions, *next)
	if err := r.Status().Update(ctx, p); err != nil {
		return err
	}
	if next.Status == metav1.ConditionFalse {
		logf.FromContext(ctx).Info("WARNING: no network isolation", "reason", next.Reason, "detail", next.Message)
		if r.Recorder != nil {
			r.Recorder.Eventf(p, nil, corev1.EventTypeWarning, "NoNetworkIsolation", "CheckNetwork", "%s", next.Message)
		}
	}
	return nil
}

func (r *SkquadPlatformReconciler) networkCondition(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform, current *metav1.Condition,
) (*metav1.Condition, error) {
	mode := platform.NetworkPolicyModeOf(p)
	if mode == platformv1alpha1.NetworkPolicyDisabled {
		return &metav1.Condition{
			Status: metav1.ConditionFalse, Reason: reasonDisabled,
			Message: "spec.networkPolicy is Disabled. " + isolationOff,
		}, nil
	}
	auto := mode == platformv1alpha1.NetworkPolicyAuto
	if current != nil && (current.Reason == reasonBlocked || (auto && current.Reason == reasonNotBlocked)) {
		return current, nil
	}

	blocked := &metav1.Condition{
		Status: metav1.ConditionTrue, Reason: reasonBlocked,
		Message: "the tool gateway confirmed that its NetworkPolicy blocks traffic",
	}
	waiting := &metav1.Condition{
		Status: metav1.ConditionUnknown, Reason: reasonWaiting,
		Message: "the tool gateway has not confirmed yet that its NetworkPolicy blocks traffic",
	}
	if !platform.ToolPlaneEnabled(p) {
		waiting.Message = "only the tool gateway can confirm that NetworkPolicy blocks traffic, and this platform has none"
		return waiting, nil
	}

	// Operators before this check needed a passing fence for both to be ready.
	_, canaryReady := reported(p, platform.ComponentFenceCanary)
	_, gatewayReady := reported(p, platform.ComponentToolGateway)
	if current == nil && canaryReady && gatewayReady {
		return blocked, nil
	}

	ask := r.FenceVerdict
	if ask == nil {
		ask = toolplane.New(components.Runtime{Client: r.Client, Scheme: r.Scheme}).FenceVerdict
	}
	verdict, err := ask(ctx, p)
	if err != nil {
		return nil, err
	}
	still := r.stillUnblocked(p.UID, verdict == toolplane.NotBlocked)
	switch {
	case verdict == toolplane.Enforced:
		return blocked, nil
	case still && auto:
		return &metav1.Condition{
			Status: metav1.ConditionFalse, Reason: reasonNotBlocked,
			Message: "The tool gateway's NetworkPolicy does not block traffic, so either this cluster's network plugin " +
				"does not enforce NetworkPolicy, or another policy allows the traffic. " + isolationOff + " For " +
				"isolation, install a plugin such as Calico or Cilium, then set spec.networkPolicy to Required.",
		}, nil
	case still:
		waiting.Message = "The tool gateway's NetworkPolicy does not block traffic, so the platform does not become " +
			"ready. Install a network plugin that enforces NetworkPolicy, such as Calico or Cilium. To run without " +
			"isolation, for development only, set spec.networkPolicy to Auto."
	}
	return waiting, nil
}
