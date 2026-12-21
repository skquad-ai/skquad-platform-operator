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
	"cmp"
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const (
	webConsolePort = 3000
	embedderPort   = 8080
)

// reconcileInterface brings up the parts people and the control plane talk
// to: the web console, and the embedder behind memory search. Both are
// optional, and a component that is switched off is removed rather than
// left running from a previous profile.
func (r *SkquadPlatformReconciler) reconcileInterface(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform, status *statusBuilder,
) (bool, error) {
	allReady := true

	if embedderEnabled(p) {
		ready, err := r.reconcileEmbedder(ctx, p)
		if err != nil {
			return false, err
		}
		status.add(ComponentEmbedder, ready)
		allReady = allReady && ready
	} else if err := r.removeEmbedder(ctx, p); err != nil {
		return false, err
	}

	if webConsoleEnabled(p) {
		ready, err := r.reconcileWebConsole(ctx, p)
		if err != nil {
			return false, err
		}
		status.add(ComponentWebConsole, ready)
		allReady = allReady && ready
	} else if err := r.removeWebConsole(ctx, p); err != nil {
		return false, err
	}

	return allReady, nil
}

// reconcileEmbedder runs llama.cpp serving the embedding model. The model
// is baked into the image, so there is no download at start, but loading
// it still takes far longer than an ordinary probe allows -- hence the
// patient readiness probe rather than a long initial delay, which would
// hold back a pod that was already serving.
func (r *SkquadPlatformReconciler) reconcileEmbedder(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.Embedder

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: embedderName(p), Namespace: p.Namespace},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labelsFor(p, ComponentEmbedder)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = selectorFor(p, ComponentEmbedder)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       embedderPort,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	}); err != nil {
		return false, err
	}

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: embedderName(p), Namespace: p.Namespace},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = labelsFor(p, ComponentEmbedder)
		dep.Spec.Replicas = replicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentEmbedder)}
		// Recreate, not RollingUpdate: two copies of a model this size
		// would need twice the memory, and on a GPU node they would
		// contend for the same device.
		dep.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
		dep.Spec.Template.Labels = labelsFor(p, ComponentEmbedder)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{{
			Name:         "tmp",
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		}}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "embedder",
			Image:           componentImage(p, repoEmbedder, spec.ComponentSpec),
			ImagePullPolicy: corev1.PullIfNotPresent,
			Ports: []corev1.ContainerPort{{
				Name:          "http",
				ContainerPort: embedderPort,
				Protocol:      corev1.ProtocolTCP,
			}},
			VolumeMounts: []corev1.VolumeMount{{Name: "tmp", MountPath: "/tmp"}},
			Resources:    spec.Resources,
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        httpProbe("/health", "http"),
				InitialDelaySeconds: 5,
				PeriodSeconds:       5,
				TimeoutSeconds:      3,
				// Loading the model can take minutes on CPU. A short
				// threshold here would restart a pod that is working.
				FailureThreshold: 60,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        httpProbe("/health", "http"),
				InitialDelaySeconds: 30,
				PeriodSeconds:       15,
				TimeoutSeconds:      5,
				FailureThreshold:    6,
			},
		}}
		return controllerutil.SetControllerReference(p, dep, r.Scheme)
	}); err != nil {
		return false, err
	}

	return deploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}

func (r *SkquadPlatformReconciler) reconcileWebConsole(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.WebConsole

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: webConsoleName(p), Namespace: p.Namespace},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labelsFor(p, ComponentWebConsole)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = selectorFor(p, ComponentWebConsole)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       80,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	}); err != nil {
		return false, err
	}

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: webConsoleName(p), Namespace: p.Namespace},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = labelsFor(p, ComponentWebConsole)
		dep.Spec.Replicas = replicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentWebConsole)}
		dep.Spec.Template.Labels = labelsFor(p, ComponentWebConsole)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		// The root filesystem is read-only, and the image optimizer needs
		// somewhere to cache. Without this it re-optimizes every request.
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{{
			Name: "next-image-cache",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					SizeLimit: ptrTo(resource.MustParse("256Mi")),
				},
			},
		}}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "web",
			Image:           componentImage(p, repoWeb, spec.ComponentSpec),
			ImagePullPolicy: corev1.PullIfNotPresent,
			Ports: []corev1.ContainerPort{{
				Name:          "http",
				ContainerPort: webConsolePort,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env: webConsoleEnv(p),
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "next-image-cache",
				MountPath: "/app/.next/cache",
			}},
			Resources: spec.Resources,
		}}
		return controllerutil.SetControllerReference(p, dep, r.Scheme)
	}); err != nil {
		return false, err
	}

	return deploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}

func webConsoleEnv(p *platformv1alpha1.SkquadPlatform) []corev1.EnvVar {
	spec := p.Spec.Components.WebConsole

	env := []corev1.EnvVar{
		// Server-side calls stay inside the cluster.
		{Name: "SKQUAD_API_BASE_URL", Value: apiServerURL(p) + "/api/v1"},
	}

	// Browser-side calls come from the user's machine, which cannot
	// resolve a Service name. Rendered only when someone has said what
	// that origin is.
	if spec.APIBaseURL != "" {
		env = append(env, corev1.EnvVar{
			Name:  "NEXT_PUBLIC_SKQUAD_API_BASE_URL",
			Value: spec.APIBaseURL,
		})
	}
	if spec.PublicBaseURL != "" {
		env = append(env, corev1.EnvVar{
			Name:  "SKQUAD_PUBLIC_BASE_URL",
			Value: spec.PublicBaseURL,
		})
	}

	// In token mode the console forwards /api/v1 to the api-server, so a
	// port-forward of the web Service alone is a working install -- without
	// it, nothing routes the browser's API calls and every page fails with
	// "Not Found". The hint is the sign-in screen's "run this" line.
	if p.Spec.AuthMode == platformv1alpha1.AuthModeToken {
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_API_FORWARD", Value: "true"},
			corev1.EnvVar{Name: "SKQUAD_TOKEN_HINT", Value: tokenSignInCommand(p)},
		)
	}

	// The console only logs people in when the platform does. In dev mode
	// there is nothing to log in to.
	if p.Spec.AuthMode == platformv1alpha1.AuthModeOIDC && p.Spec.OIDC != nil {
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_OIDC_ISSUER", Value: p.Spec.OIDC.Issuer},
			corev1.EnvVar{Name: "SKQUAD_OIDC_CLIENT_ID", Value: p.Spec.OIDC.Audience},
		)
		// The console's own secret wins over the platform-wide one.
		if ref := cmp.Or(spec.OIDCSecret, p.Spec.OIDC.ClientSecret); ref != nil {
			env = append(env, optionalSecretEnv("SKQUAD_OIDC_CLIENT_SECRET", ref.Name, cmp.Or(ref.Key, "client-secret")))
		}
		if spec.PublicBaseURL != "" {
			env = append(env, corev1.EnvVar{
				Name:  "SKQUAD_OIDC_REDIRECT_URL",
				Value: spec.PublicBaseURL + "/auth/callback",
			})
		}
	}

	return env
}

// removeEmbedder and removeWebConsole take a component away when it is
// switched off. Reconciliation is level-triggered, so "not mentioned" has
// to mean "gone", not "left as it was".
func (r *SkquadPlatformReconciler) removeEmbedder(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return r.deleteOwned(ctx, p, embedderName(p),
		&appsv1.Deployment{}, &corev1.Service{})
}

func (r *SkquadPlatformReconciler) removeWebConsole(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return r.deleteOwned(ctx, p, webConsoleName(p),
		&appsv1.Deployment{}, &corev1.Service{})
}

// deleteOwned removes objects of the given kinds that share one name.
func (r *SkquadPlatformReconciler) deleteOwned(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform, name string, kinds ...client.Object,
) error {
	for _, obj := range kinds {
		obj.SetName(name)
		obj.SetNamespace(p.Namespace)
		if err := client.IgnoreNotFound(r.Delete(ctx, obj)); err != nil {
			return fmt.Errorf("removing %s: %w", name, err)
		}
	}
	return nil
}
