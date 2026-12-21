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

package platform_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// These specs need no cluster, not even envtest: everything in the platform
// package is a pure function of the spec.
func TestPlatform(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Platform Suite")
}

// validPlatform is the smallest spec the CRD accepts, mirroring the
// controller suite's helper.
func validPlatform(name string) *platformv1alpha1.SkquadPlatform {
	return &platformv1alpha1.SkquadPlatform{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: platformv1alpha1.SkquadPlatformSpec{
			Version:  "0.2",
			AuthMode: "oidc",
			OIDC: &platformv1alpha1.OIDCSpec{
				Issuer:      "https://issuer.invalid/realms/skquad",
				Audience:    "skquad",
				AdminGroups: []string{"skquad-admins"},
			},
			Database: platformv1alpha1.DatabaseSpec{
				Mode: platformv1alpha1.DatabaseBundled,
			},
		},
	}
}
