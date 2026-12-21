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
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const (
	webConsolePort = 3000
	embedderPort   = 8080
)

func (r *SkquadPlatformReconciler) reconcileInterface(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform, status *statusBuilder,
) (bool, error) {
	allReady := true

	if platform.EmbedderEnabled(p) {
		ready, err := r.reconcileEmbedder(ctx, p)
		if err != nil {
			return false, err
		}
		status.add(platform.ComponentEmbedder, ready)
		allReady = allReady && ready
	} else if err := r.removeEmbedder(ctx, p); err != nil {
		return false, err
	}

	if platform.WebConsoleEnabled(p) {
		ready, err := r.reconcileWebConsole(ctx, p)
		if err != nil {
			return false, err
		}
		status.add(platform.ComponentWebConsole, ready)
		allReady = allReady && ready
	} else if err := r.removeWebConsole(ctx, p); err != nil {
		return false, err
	}

	return allReady, nil
}

func (r *SkquadPlatformReconciler) reconcileEmbedder(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.Embedder

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.EmbedderName(p), Namespace: p.Namespace},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentEmbedder)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentEmbedder)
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
		ObjectMeta: metav1.ObjectMeta{Name: platform.EmbedderName(p), Namespace: p.Namespace},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentEmbedder)
		dep.Spec.Replicas = replicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentEmbedder)}
		dep.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentEmbedder)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{{
			Name:         "tmp",
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		}}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "embedder",
			Image:           platform.ComponentImage(p, platform.RepoEmbedder, spec.ComponentSpec),
			ImagePullPolicy: platform.PullPolicy(platform.ComponentImage(p, platform.RepoEmbedder, spec.ComponentSpec)),
			Ports: []corev1.ContainerPort{{
				Name:          "http",
				ContainerPort: embedderPort,
				Protocol:      corev1.ProtocolTCP,
			}},
			VolumeMounts: []corev1.VolumeMount{{Name: "tmp", MountPath: "/tmp"}},
			Resources:    platform.WithMemoryDefaults(spec.Resources, "1Gi", "4Gi"),
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        httpProbe("/health", "http"),
				InitialDelaySeconds: 5,
				PeriodSeconds:       5,
				TimeoutSeconds:      3,
				FailureThreshold:    60,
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
		ObjectMeta: metav1.ObjectMeta{Name: platform.WebConsoleName(p), Namespace: p.Namespace},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentWebConsole)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentWebConsole)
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
		ObjectMeta: metav1.ObjectMeta{Name: platform.WebConsoleName(p), Namespace: p.Namespace},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentWebConsole)
		dep.Spec.Replicas = replicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentWebConsole)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentWebConsole)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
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
			Image:           platform.ComponentImage(p, platform.RepoWeb, spec.ComponentSpec),
			ImagePullPolicy: platform.PullPolicy(platform.ComponentImage(p, platform.RepoWeb, spec.ComponentSpec)),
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
			Resources: platform.WithMemoryDefaults(spec.Resources, "128Mi", "512Mi"),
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
		{Name: "SKQUAD_API_BASE_URL", Value: apiServerURL(p) + "/api/v1"},
	}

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

	if p.Spec.AuthMode == platformv1alpha1.AuthModeToken {
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_API_FORWARD", Value: "true"},
			corev1.EnvVar{Name: "SKQUAD_TOKEN_HINT", Value: tokenSignInCommand(p)},
		)
	}

	if p.Spec.AuthMode == platformv1alpha1.AuthModeOIDC && p.Spec.OIDC != nil {
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_OIDC_ISSUER", Value: p.Spec.OIDC.Issuer},
			corev1.EnvVar{Name: "SKQUAD_OIDC_CLIENT_ID", Value: p.Spec.OIDC.Audience},
		)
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

func (r *SkquadPlatformReconciler) removeEmbedder(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return r.deleteOwned(ctx, p, platform.EmbedderName(p),
		&appsv1.Deployment{}, &corev1.Service{})
}

func (r *SkquadPlatformReconciler) removeWebConsole(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return r.deleteOwned(ctx, p, platform.WebConsoleName(p),
		&appsv1.Deployment{}, &corev1.Service{})
}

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
