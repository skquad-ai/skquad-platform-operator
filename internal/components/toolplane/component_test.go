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
	"reflect"
	"testing"
)

func TestOutsideCIDRs(t *testing.T) {
	k3s := []string{"10.42.0.0/16", "10.43.0.0/16"}
	cases := []struct {
		name  string
		cidrs []string
		ips   []string
		want  []string
	}{
		{"inside", k3s, []string{"10.42.1.7"}, nil},
		{"minikube pod against k3s ranges", k3s, []string{"10.244.0.12"}, []string{"10.244.0.12"}},
		{"minikube pod against its own ranges", []string{"10.244.0.0/16", "10.96.0.0/12"}, []string{"10.244.0.12"}, nil},
		{"dual stack", []string{"10.42.0.0/16", "fd00::/48"}, []string{"10.42.0.3", "fd00::3", "fd01::3"}, []string{"fd01::3"}},
		{"no pod yet", k3s, nil, nil},
		{"unparseable entries are skipped", []string{"nope", "10.42.0.0/16"}, []string{"", "10.42.0.3"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := OutsideCIDRs(tc.cidrs, tc.ips); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
