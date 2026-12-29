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
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFenceVerdict(t *testing.T) {
	const (
		reach80  = "canary c:80: REACHABLE: egress fence is not enforced (blocked streak 0/3)"
		reach443 = "canary c:443: REACHABLE: egress fence is not enforced (blocked streak 0/3)"
		block443 = "canary c:443: blocked (timeout) (blocked streak 1/3)"
	)
	cases := []struct {
		name  string
		state fenceState
		want  Verdict
	}{
		{"blocked", fenceState{Applied: true, Verifier: "probe"}, Enforced},
		{"every target reachable", fenceState{Verifier: "probe", Note: reach80 + "; " + reach443}, NotBlocked},
		{"one target reachable", fenceState{Verifier: "probe", Note: reach80 + "; " + block443}, Unproven},
		{"the word alone", fenceState{Verifier: "probe", Note: "canary REACHABLE.example:80: inconclusive (dns)"}, Unproven},
		{"no conclusive probe", fenceState{Verifier: "probe", Note: "canary c:80: inconclusive (dns)"}, Unproven},
		{"no note", fenceState{Verifier: "probe"}, Unproven},
		{"static proves nothing", fenceState{Applied: true, Verifier: "static"}, Unproven},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.state.verdict(); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFetchFence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/verify-boundary" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"applied":false,"verifier":"probe","checked_at":"2026-12-29T00:00:00Z","note":"REACHABLE"}`))
	}))
	defer srv.Close()
	got, err := fetchFence(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if want := (fenceState{Verifier: "probe", Note: "REACHABLE"}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if _, err := fetchFence(context.Background(), srv.URL+"/missing"); err == nil {
		t.Fatal("a 404 was read as a fence result")
	}
}
