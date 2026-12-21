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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
)

// A fresh install writes a Deployment and then reads it back to judge
// readiness. The write goes to the API server and the read comes from an
// informer cache, so for the moment before that cache catches up the read
// returns NotFound. Nothing is wrong -- an object created a moment ago is
// not ready either way -- but returning an error makes the controller log
// it at ERROR and makes a normal install look like a failing one.
var _ = Describe("Startup readiness reads", func() {
	ctx := context.Background()

	It("reports a Deployment that is not there yet as not ready, without an error", func() {
		missing := types.NamespacedName{Name: "never-created", Namespace: "default"}

		ready, err := components.DeploymentReadyByKey(ctx, k8sClient, missing)

		Expect(err).NotTo(HaveOccurred(), "an absent Deployment is a wait, not a failure")
		Expect(ready).To(BeFalse())
	})

	// Several things write to a SkquadPlatform while it converges: this
	// controller's own status writes and the watches that fire as each
	// component appears. A write from a copy that has since gone stale is
	// refused with a conflict. That is the API server working as intended,
	// and the cure is to read again and retry -- which is what a requeue
	// does. Logging it at ERROR says an install is failing when it is not.
	It("recognises a conflict through the wrapping each phase adds", func() {
		p := validPlatform("stale-status")
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		DeferCleanup(func() { deletePlatform(ctx, client.ObjectKeyFromObject(p)) })

		// Take a copy, then move the live object on so the copy is stale.
		stale := p.DeepCopy()
		live := &platformv1alpha1.SkquadPlatform{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(p), live)).To(Succeed())
		live.Status.Phase = platformv1alpha1.PhaseDatabase
		Expect(k8sClient.Status().Update(ctx, live)).To(Succeed())

		_, err := (&SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}).
			finish(ctx, stale, &statusBuilder{}, platformv1alpha1.PhaseControl)
		Expect(err).To(HaveOccurred(), "the stale write has to be refused for this test to mean anything")

		// Reconcile sees this error only after a phase has wrapped it, and
		// absorbs it by matching on IsConflict. If wrapping hid the reason,
		// every conflict would go back to being logged as a failure.
		Expect(apierrors.IsConflict(err)).To(BeTrue())
		Expect(apierrors.IsConflict(fmt.Errorf("database phase: %w", err))).To(BeTrue())
	})

	// A phase that fails returns before the status is written, so the
	// status keeps saying whatever the last good pass said. That is how an
	// install blocked by an RBAC refusal in Extras went on reporting
	// "Interface": kubectl, and anything reading it, described a platform
	// that was still making progress. The error has to reach the status.
	It("puts a phase failure on the resource, not only in the log", func() {
		p := validPlatform("phase-failure")
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		DeferCleanup(func() { deletePlatform(ctx, client.ObjectKeyFromObject(p)) })

		r := &SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		boom := fmt.Errorf("extras phase: clusterroles.rbac.authorization.k8s.io is forbidden")
		Expect(r.reportPhaseError(ctx, client.ObjectKeyFromObject(p), boom)).To(Succeed())

		var got platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(p), &got)).To(Succeed())

		cond := findCondition(got.Status.Conditions, platformv1alpha1.ConditionReady)
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		Expect(cond.Reason).To(Equal("PhaseFailed"))
		Expect(cond.Message).To(ContainSubstring("is forbidden"),
			"whoever reads this needs the reason, not just that something failed")
	})

	It("still surfaces readiness once the Deployment exists", func() {
		dep := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "present", Namespace: "default"},
			Spec: appsv1.DeploymentSpec{
				Replicas: ptr.To(int32(1)),
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "present"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "present"}},
					Spec: corev1.PodSpec{Containers: []corev1.Container{{
						Name:  "c",
						Image: "busybox",
					}}},
				},
			},
		}
		Expect(k8sClient.Create(ctx, dep)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, dep) })

		key := types.NamespacedName{Name: dep.Name, Namespace: dep.Namespace}

		ready, err := components.DeploymentReadyByKey(ctx, k8sClient, key)
		Expect(err).NotTo(HaveOccurred())
		Expect(ready).To(BeFalse(), "nothing has reported replicas yet")

		dep.Status.ObservedGeneration = dep.Generation
		dep.Status.Replicas = 1
		dep.Status.UpdatedReplicas = 1
		dep.Status.ReadyReplicas = 1
		Expect(k8sClient.Status().Update(ctx, dep)).To(Succeed())

		ready, err = components.DeploymentReadyByKey(ctx, k8sClient, key)
		Expect(err).NotTo(HaveOccurred())
		Expect(ready).To(BeTrue())
	})
})
