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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	reasonRequired   = "RequiredBySpec"

	isolationOff = "skquad runs without network isolation: agents, tools, the browser and the " +
		"terminal can reach each other and the rest of the cluster. Use it for development only."
)

// checkNetwork records whether policies work. An answer from the gateway
// stands for good: a later failure must never drop the policies, and a
// gateway running without them cannot answer again.
func (r *SkquadPlatformReconciler) checkNetwork(ctx context.Context, p *platformv1alpha1.SkquadPlatform) error {
	current := meta.FindStatusCondition(p.Status.Conditions, platformv1alpha1.ConditionNetworkPolicyEnforced)
	next, err := r.networkCondition(ctx, p, current)
	if err != nil || next == nil {
		return err
	}
	if current != nil && current.Reason == next.Reason {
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
	switch platform.NetworkPolicyModeOf(p) {
	case platformv1alpha1.NetworkPolicyDisabled:
		return &metav1.Condition{
			Status: metav1.ConditionFalse, Reason: reasonDisabled,
			Message: "spec.networkPolicy is Disabled. " + isolationOff,
		}, nil
	case platformv1alpha1.NetworkPolicyRequired:
		return &metav1.Condition{
			Status: metav1.ConditionUnknown, Reason: reasonRequired,
			Message: "spec.networkPolicy is Required, so every policy is created and the tool gateway waits until they work",
		}, nil
	}

	if current != nil {
		if current.Reason == reasonBlocked || current.Reason == reasonNotBlocked {
			return nil, nil
		}
		meta.RemoveStatusCondition(&p.Status.Conditions, platformv1alpha1.ConditionNetworkPolicyEnforced)
	}
	if !platform.ToolPlaneEnabled(p) {
		return nil, nil
	}
	ask := r.FenceVerdict
	if ask == nil {
		ask = toolplane.New(components.Runtime{Client: r.Client, Scheme: r.Scheme}).FenceVerdict
	}
	verdict, err := ask(ctx, p)
	if err != nil {
		return nil, err
	}
	switch verdict {
	case toolplane.Enforced:
		return &metav1.Condition{
			Status: metav1.ConditionTrue, Reason: reasonBlocked,
			Message: "the tool gateway confirmed that its NetworkPolicy blocks traffic",
		}, nil
	case toolplane.NotEnforced:
		return &metav1.Condition{
			Status: metav1.ConditionFalse, Reason: reasonNotBlocked,
			Message: "The tool gateway's NetworkPolicy does not block traffic, so this cluster's network plugin " +
				"does not enforce it and the policies were removed. " + isolationOff + " For isolation, install a " +
				"plugin such as Calico or Cilium, then set spec.networkPolicy to Required.",
		}, nil
	}
	return nil, nil
}
