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
	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// Component names as they appear in status.components and in the names of
// the objects each one owns.
const (
	ComponentPostgres  = "postgres"
	ComponentApiServer = "api-server"
)

func postgresName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-postgres"
}

func postgresSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-postgres"
}

// labelsFor is the label set every owned object carries. The component
// label is what tells two Deployments of the same platform apart.
func labelsFor(p *platformv1alpha1.SkquadPlatform, component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "skquad",
		"app.kubernetes.io/instance":   p.Name,
		"app.kubernetes.io/component":  component,
		"app.kubernetes.io/managed-by": "skquad-platform-operator",
	}
}

func selectorFor(p *platformv1alpha1.SkquadPlatform, component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":      "skquad",
		"app.kubernetes.io/instance":  p.Name,
		"app.kubernetes.io/component": component,
	}
}
