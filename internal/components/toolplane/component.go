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

// Package toolplane installs the tool gateway and the fence canary that
// proves the egress NetworkPolicy is enforced.
package toolplane

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

// CanaryPatience is how long the fence canary may stay unready before the
// platform reports Degraded instead of waiting.
var CanaryPatience = 10 * time.Minute

type reconciler struct{ components.Runtime }

// ToolPlane is the tool-gateway plus fence-canary component.
type ToolPlane struct{ reconciler }

func New(rt components.Runtime) ToolPlane { return ToolPlane{reconciler{rt}} }

func (ToolPlane) Enabled(p *platformv1alpha1.SkquadPlatform) bool {
	return platform.ToolPlaneEnabled(p)
}

func (c ToolPlane) Reconcile(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) ([]components.Status, error) {
	toolReady, canaryReady, err := c.reconcileToolPlane(ctx, p)
	if err != nil {
		return nil, err
	}
	if !platform.NetworkIsolated(p) {
		return []components.Status{{Name: platform.ComponentToolGateway, Ready: toolReady}}, nil
	}
	statuses := []components.Status{
		{Name: platform.ComponentFenceCanary, Ready: canaryReady},
		{Name: platform.ComponentToolGateway, Ready: toolReady},
	}
	msg, err := c.canaryOutsideClusterCIDRs(ctx, p)
	if err != nil {
		return nil, err
	}
	if msg != "" {
		return statuses, &components.Degraded{Reason: "ClusterCIDRsMismatch", Message: msg}
	}
	if msg := c.canaryStuck(ctx, p, canaryReady); msg != "" {
		return statuses, &components.Degraded{Reason: "FenceCanaryNotPassing", Message: msg}
	}
	if msg := c.gatewayStuck(ctx, p, toolReady, canaryReady); msg != "" {
		return statuses, &components.Degraded{Reason: "EgressFenceNotEnforced", Message: msg}
	}
	return statuses, nil
}

func (c ToolPlane) Remove(ctx context.Context, p *platformv1alpha1.SkquadPlatform) error {
	return c.removeToolPlane(ctx, p)
}

func (r reconciler) canaryStuck(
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
	if waited < CanaryPatience {
		return ""
	}
	return fmt.Sprintf("the fence canary has not passed in %s. It passes only once the egress "+
		"NetworkPolicy provably blocks traffic, so either its pods are not running, or the CNI "+
		"does not enforce NetworkPolicy. Without "+
		"enforcement the tool gateway stays unready: install an enforcing CNI, or set "+
		"spec.networkPolicy to Auto to run without isolation, for development only.", waited)
}

func (r reconciler) canaryIPs(ctx context.Context, p *platformv1alpha1.SkquadPlatform) ([]string, error) {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(p.Namespace),
		client.MatchingLabels(platform.SelectorFor(p, platform.ComponentFenceCanary))); err != nil {
		return nil, err
	}
	var ips []string
	for _, pod := range pods.Items {
		for _, ip := range pod.Status.PodIPs {
			ips = append(ips, ip.IP)
		}
	}
	return ips, nil
}

func (r reconciler) canaryOutsideClusterCIDRs(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (string, error) {
	ips, err := r.canaryIPs(ctx, p)
	if err != nil {
		return "", err
	}
	cidrs := platform.ClusterCIDRs(p)
	outside := OutsideCIDRs(cidrs, ips)
	if len(outside) == 0 {
		return "", nil
	}
	return fmt.Sprintf("the fence canary pod has IP %s, which is outside "+
		"spec.components.toolGateway.clusterCIDRs %v. Those ranges must cover this cluster's pod "+
		"and service networks: the tool gateway may reach the internet except them, so a pod "+
		"outside them is reachable and the gateway stays unready. The defaults are k3s's. Set "+
		"clusterCIDRs to this cluster's ranges; on kubeadm, kind and minikube find them with: "+
		"kubectl cluster-info dump | grep -E 'cluster-cidr|service-cluster-ip-range'",
		strings.Join(outside, ", "), cidrs), nil
}

// OutsideCIDRs returns the addresses that no range contains. An address or
// range that does not parse is skipped.
func OutsideCIDRs(cidrs, ips []string) []string {
	var prefixes []netip.Prefix
	for _, c := range cidrs {
		if prefix, err := netip.ParsePrefix(c); err == nil {
			prefixes = append(prefixes, prefix)
		}
	}
	var outside []string
	for _, raw := range ips {
		addr, err := netip.ParseAddr(raw)
		if err != nil {
			continue
		}
		covered := false
		for _, prefix := range prefixes {
			if prefix.Contains(addr.Unmap()) {
				covered = true
				break
			}
		}
		if !covered {
			outside = append(outside, raw)
		}
	}
	return outside
}

func (r reconciler) gatewayStuck(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform, gatewayReady, canaryReady bool,
) string {
	if gatewayReady || !canaryReady {
		return ""
	}
	var dep appsv1.Deployment
	key := types.NamespacedName{Name: platform.ToolGatewayName(p), Namespace: p.Namespace}
	if err := r.Get(ctx, key, &dep); err != nil {
		return ""
	}
	waited := time.Since(dep.CreationTimestamp.Time).Round(time.Minute)
	if waited < CanaryPatience {
		return ""
	}
	return fmt.Sprintf("the tool gateway has not become ready in %s although the fence canary is "+
		"running. The gateway is ready only once it cannot reach the canary, so either the CNI "+
		"does not enforce NetworkPolicy, or spec.components.toolGateway.clusterCIDRs %v do not "+
		"cover this cluster's pod and service networks. See: kubectl -n %s logs deploy/%s. To run "+
		"without isolation, for development only, set spec.networkPolicy to Auto.",
		waited, platform.ClusterCIDRs(p), p.Namespace, platform.ToolGatewayName(p))
}
