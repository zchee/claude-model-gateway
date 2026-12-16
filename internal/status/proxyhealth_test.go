// Copyright 2026 The claude-model-gateway Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package status_test

import (
	"io"
	"net/http"
	"testing"

	gocmp "github.com/google/go-cmp/cmp"
)

// TestStatusProxyHealthz decides when a sample asks the installed proxy's /healthz and what it records: a proxy whose
// listing is held up by a slow provider catalog still answers /healthz, and the report must not call it down.
func TestStatusProxyHealthz(t *testing.T) {
	type outcome struct {
		// State is the sampled Codex readiness state.
		State string
		// ProxyHealthz is the snapshot's record of the proxy's /healthz.
		ProxyHealthz bool
		// HealthzRequests is how many /healthz requests the proxy port answered.
		HealthzRequests int
	}
	tests := map[string]struct {
		// installed places a file at the installed proxy path, so that the readiness asks /v1/models.
		installed bool
		// models and healthz answer the proxy's /v1/models and /healthz.
		models, healthz http.HandlerFunc
		want            outcome
	}{
		// Rejects a sample that reports a proxy as gone when only its listing failed.
		"success: a proxy whose listing fails but whose /healthz answers is recorded as running": {
			installed: true,
			models:    statusTStatus(http.StatusServiceUnavailable),
			healthz:   statusTOK,
			want:      outcome{State: "proxy-down", ProxyHealthz: true, HealthzRequests: 1},
		},
		// Rejects a sample that records any answer of /healthz as a running proxy.
		"error: a proxy whose /healthz is missing too is not recorded as running": {
			installed: true,
			models:    statusTStatus(http.StatusServiceUnavailable),
			healthz:   statusTStatus(http.StatusNotFound),
			want:      outcome{State: "proxy-down", HealthzRequests: 1},
		},
		// Rejects a probe that follows a redirect: the proxy never redirects its health route.
		"error: a redirecting /healthz is not an answer": {
			installed: true,
			models:    statusTStatus(http.StatusServiceUnavailable),
			healthz: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/v1/models", http.StatusFound)
			},
			want: outcome{State: "proxy-down", HealthzRequests: 1},
		},
		// Rejects a sample that asks /healthz of a proxy that already listed its models.
		"success: a proxy that lists its models is not asked /healthz": {
			installed: true,
			models:    statusTOK,
			healthz:   statusTOK,
			want:      outcome{State: "auth-missing"},
		},
		// Rejects a sample that asks /healthz when no proxy is installed and /v1/models was never asked.
		"success: without an installed proxy /healthz is not asked": {
			models:  statusTStatus(http.StatusServiceUnavailable),
			healthz: statusTOK,
			want:    outcome{State: "binary-missing"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := statCoreTNewFixture(t)
			proxy := statCoreTServe(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/models":
					tt.models(w, r)
				case "/healthz":
					tt.healthz(w, r)
				default:
					http.NotFound(w, r)
				}
			})
			listing := statCoreTServe(t, statCoreTAnswer("/healthz", `{"ok":true,"version":"1.2.3"}`))
			f.env["CODEX_GATEWAY_PROXY_PORT"] = proxy.port
			f.env["CODEX_GATEWAY_PORT"] = listing.port
			if tt.installed {
				f.writeState(t, "bin/"+statCoreTProxyName(), "")
			}

			got, ok := statCoreTRead(t, f.call())
			if !ok {
				return
			}
			sampled := outcome{State: got.Codex.State, ProxyHealthz: got.ProxyHealthz, HealthzRequests: proxy.requests("/healthz")}
			if diff := gocmp.Diff(tt.want, sampled); diff != "" {
				t.Errorf("Read() proxy health mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// statusTOK answers 200 with a small JSON body.
func statusTOK(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"ok":true}`)
}

// statusTStatus answers code with an empty body.
func statusTStatus(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}
