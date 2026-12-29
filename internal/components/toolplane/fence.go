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

package toolplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

type Verdict int

const (
	Unproven Verdict = iota
	Enforced
	NotEnforced
)

// FencePatience is how long a CNI gets to apply the gateway's policy.
const FencePatience = time.Minute

type fenceState struct {
	Applied  bool   `json:"applied"`
	Verifier string `json:"verifier"`
	Note     string `json:"note"`
}

func (f fenceState) verdict(running time.Duration) Verdict {
	switch {
	case f.Verifier != "probe":
		return Unproven
	case f.Applied:
		return Enforced
	case strings.Contains(f.Note, "REACHABLE") && running > FencePatience:
		return NotEnforced
	}
	return Unproven
}

// FenceVerdict asks the running tool gateway whether its egress policy blocks
// traffic. Ranges that miss the canary look the same as no enforcement, so
// they prove nothing.
func (c ToolPlane) FenceVerdict(ctx context.Context, p *platformv1alpha1.SkquadPlatform) (Verdict, error) {
	ips, err := c.canaryIPs(ctx, p)
	if err != nil || len(ips) == 0 || len(OutsideCIDRs(platform.ClusterCIDRs(p), ips)) > 0 {
		return Unproven, err
	}
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.InNamespace(p.Namespace),
		client.MatchingLabels(platform.SelectorFor(p, platform.ComponentToolGateway))); err != nil {
		return Unproven, err
	}
	for _, pod := range pods.Items {
		since, ok := runningSince(&pod)
		if !ok {
			continue
		}
		state, err := fetchFence(ctx, "http://"+net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(platform.ToolGatewayPort)))
		if err != nil {
			continue
		}
		if v := state.verdict(time.Since(since)); v != Unproven {
			return v, nil
		}
	}
	return Unproven, nil
}

func runningSince(pod *corev1.Pod) (time.Time, bool) {
	if !pod.DeletionTimestamp.IsZero() || pod.Status.PodIP == "" || len(pod.Status.ContainerStatuses) == 0 {
		return time.Time{}, false
	}
	running := pod.Status.ContainerStatuses[0].State.Running
	if running == nil {
		return time.Time{}, false
	}
	return running.StartedAt.Time, true
}

func fetchFence(ctx context.Context, base string) (fenceState, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var state fenceState
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/internal/verify-boundary", nil)
	if err != nil {
		return state, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return state, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return state, fmt.Errorf("verify-boundary answered %s", resp.Status)
	}
	return state, json.NewDecoder(resp.Body).Decode(&state)
}
