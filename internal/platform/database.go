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

package platform

import (
	"fmt"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const (
	PostgresDatabase = "skquad"
	PostgresUser     = "skquad"
	PostgresPort     = 5432

	// DatabaseURLKey is the secret key holding the api server's database URL.
	DatabaseURLKey = "url"
	// LitellmURLKey is the secret key holding the llm gateway's database URL.
	LitellmURLKey = "litellm-url"
	// LlmGatewayMasterKeyID is the secret key holding the LiteLLM master key.
	LlmGatewayMasterKeyID = "master-key"
)

func LitellmURL(p *platformv1alpha1.SkquadPlatform, password string) string {
	return fmt.Sprintf("postgres://%s:%s@%s.%s.svc.cluster.local:%d/%s?sslmode=disable&schema=litellm",
		PostgresUser, password, PostgresName(p), p.Namespace, PostgresPort, PostgresDatabase)
}

// DatabaseSecretRef names the secret and key holding the database URL the
// api server uses.
func DatabaseSecretRef(p *platformv1alpha1.SkquadPlatform) (name, key string) {
	if p.Spec.Database.Mode == platformv1alpha1.DatabaseExternal {
		ref := p.Spec.Database.External
		k := ref.Key
		if k == "" {
			k = DatabaseURLKey
		}
		return ref.Name, k
	}
	return PostgresSecretName(p), DatabaseURLKey
}

// LlmGatewayDatabaseRef names the secret and key holding the database URL the
// llm gateway uses.
func LlmGatewayDatabaseRef(p *platformv1alpha1.SkquadPlatform) (name, key string) {
	if p.Spec.Database.Mode == platformv1alpha1.DatabaseExternal {
		return DatabaseSecretRef(p)
	}
	return PostgresSecretName(p), LitellmURLKey
}

// MasterKeySecretRef names the secret and key holding the LiteLLM master key.
func MasterKeySecretRef(p *platformv1alpha1.SkquadPlatform) (name, key string) {
	if ref := p.Spec.Components.LlmGateway.MasterKeySecret; ref != nil {
		k := ref.Key
		if k == "" {
			k = LlmGatewayMasterKeyID
		}
		return ref.Name, k
	}
	return LlmGatewaySecretName(p), LlmGatewayMasterKeyID
}
