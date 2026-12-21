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
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func withMemoryDefaults(spec corev1.ResourceRequirements, request, limit string) corev1.ResourceRequirements {
	out := *spec.DeepCopy()
	if out.Requests == nil {
		out.Requests = corev1.ResourceList{}
	}
	if out.Limits == nil {
		out.Limits = corev1.ResourceList{}
	}
	if _, ok := out.Requests[corev1.ResourceMemory]; !ok {
		out.Requests[corev1.ResourceMemory] = resource.MustParse(request)
	}
	if _, ok := out.Limits[corev1.ResourceMemory]; !ok {
		l := resource.MustParse(limit)
		if r := out.Requests[corev1.ResourceMemory]; r.Cmp(l) > 0 {
			l = r
		}
		out.Limits[corev1.ResourceMemory] = l
	}
	return out
}
