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

//go:build process

package models_test

import (
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/zchee/claude-model-gateway/internal/cli/models"
	"github.com/zchee/claude-model-gateway/internal/paths"
)

const (
	signinTListing = `{"data":[
    {"id":"claude-sonnet-5-5","display_name":"Claude Sonnet 5.5"},
    {"id":"claude-gpt-6.1-sol[1m]","display_name":"GPT-6.1-sol (Codex)"},
    {"id":"claude-grok-4.7[1m]","display_name":"Grok 4.7"},
    {"id":"claude-grok-4.7-fast[1m]","display_name":"Grok 4.7 fast"},
    {"id":"claude-kimi-k4","display_name":"kimi-k4 (Kimi)"},
    {"id":"claude-kimi-k5","display_name":"kimi-k5 (Kimi)"},
    {"id":"claude-gemini/gemini-4-carbon[1m]","display_name":"gemini/gemini-4-carbon (Gemini API)"},
    {"id":"claude-gemini-4-argon[1m]","display_name":"gemini-4-argon (Vertex AI)"},
    {"id":"claude-glm-5.3","display_name":"glm-5.3 (OpenCode)"},
    {"id":"claude-local/gguf","display_name":"local/gguf (Local GGUF)"},
    {"id":"unattributed"}
  ],"has_more":false}`

	// signinTAllReady answers every status command as signed in.
	signinTAllReady = "exit 0"
	signinTGrokAuth = `{"https://auth.x.ai::fixture-client":{"key":"fixture-token"}}`
)

// TestModelsHidesSignedOutProviders decides which rows the command leaves out: those whose sign-in is known to be
// missing, and no others.
func TestModelsHidesSignedOutProviders(t *testing.T) {
	all := []string{
		"claude-sonnet-5-5", "claude-gpt-6.1-sol[1m]", "claude-grok-4.7[1m]", "claude-grok-4.7-fast[1m]", "claude-kimi-k4", "claude-kimi-k5",
		"claude-gemini/gemini-4-carbon[1m]", "claude-gemini-4-argon[1m]", "claude-glm-5.3", "claude-local/gguf", "unattributed",
	}
	without := func(ids ...string) []string {
		var kept []string
		for _, id := range all {
			if !strings.Contains(" "+strings.Join(ids, " ")+" ", " "+id+" ") {
				kept = append(kept, id)
			}
		}
		return kept
	}
	const openCode = "claude-glm-5.3"
	notice := func(names string) string {
		return "model-gateway: models not listed because their provider has no sign-in: " + names +
			". Run doctor for how to sign in, or models --all to list them.\n"
	}

	tests := map[string]struct {
		args       []string
		status     string // body of the fake proxy's status command; empty installs no proxy
		grokAuth   string
		wantIDs    []string
		wantNotice string
	}{
		// OpenCode has no status command: its key is looked up directly, and this fixture sets none.
		"success: only the provider without a key is left out": {
			status: signinTAllReady, grokAuth: signinTGrokAuth,
			wantIDs: without(openCode), wantNotice: notice("opencode 1"),
		},
		"success: every row of a signed-out provider is left out": {
			status: `case "$1" in codex|kimi) exit 1;; esac; exit 0`, grokAuth: signinTGrokAuth,
			wantIDs:    without("claude-gpt-6.1-sol[1m]", "claude-kimi-k4", "claude-kimi-k5", openCode),
			wantNotice: notice("codex 1, kimi 2, opencode 1"),
		},
		"success: a missing API key is a missing sign-in": {
			status:   `case "$1" in gemini) echo "API key configured: false"; exit 2;; esac; exit 0`,
			grokAuth: signinTGrokAuth,
			wantIDs:  without("claude-gemini/gemini-4-carbon[1m]", openCode), wantNotice: notice("gemini 1, opencode 1"),
		},
		// The gateway's own Grok backend and the proxy hold separate Grok sign-ins.
		"success: a missing Grok CLI sign-in leaves the proxy's Grok rows": {
			status:  signinTAllReady,
			wantIDs: without("claude-grok-4.7[1m]", openCode), wantNotice: notice("grok (Grok CLI) 1, opencode 1"),
		},
		"success: a missing proxy Grok sign-in leaves the Grok CLI rows": {
			status: `case "$1" in grok) exit 1;; esac; exit 0`, grokAuth: signinTGrokAuth,
			wantIDs: without("claude-grok-4.7-fast[1m]", openCode), wantNotice: notice("grok 1, opencode 1"),
		},
		// Catches treating any failed status as signed out. Vertex AI has no project here, a setting and not a sign-in.
		"success: an unknown status or an invalid setting keeps the rows": {
			status: "exit 2", grokAuth: signinTGrokAuth,
			wantIDs: without(openCode), wantNotice: notice("opencode 1"),
		},
		"success: all prints every row without a notice": {
			args: []string{"--all"}, status: "exit 1", wantIDs: all,
		},
		"success: a provider that is not signed in has no rows": {
			args: []string{"kimi"}, status: "exit 1", wantIDs: []string{}, wantNotice: notice("kimi 2"),
		},
		"success: all applies to one provider": {
			args: []string{"--all", "kimi"}, status: "exit 1", wantIDs: []string{"claude-kimi-k4", "claude-kimi-k5"},
		},
		// The document goes to stderr with --json, so a notice there would break it.
		"success: json prints no notice": {
			args: []string{"--json"}, status: signinTAllReady, grokAuth: signinTGrokAuth, wantIDs: without(openCode),
		},
		"success: without an installed proxy nothing can be checked and every row stays": {
			wantIDs: all,
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, signinTListing)
	}))
	defer srv.Close()
	port := serverPort(t, srv)

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var logBuf, outBuf, errBuf strings.Builder
			call := testCall(t, port, tt.args, &logBuf, &outBuf, &errBuf)
			if tt.status != "" {
				state, err := call.Paths.StateDir()
				if err != nil {
					t.Fatal(err)
				}
				signinTWrite(t, paths.ProxyBinary(state), "#!/bin/sh\n"+tt.status+"\n", 0o700)
			}
			if tt.grokAuth != "" {
				home, err := call.Paths.GrokHome()
				if err != nil {
					t.Fatal(err)
				}
				signinTWrite(t, filepath.Join(home, "auth.json"), tt.grokAuth, 0o600)
			}

			if status := models.RunArgs(t.Context(), call, tt.args); status != 0 {
				t.Fatalf("RunArgs(%q) status = %d, stderr = %q", tt.args, status, errBuf.String())
			}
			document, gotNotice := logBuf.String(), errBuf.String()
			if len(tt.args) > 0 && tt.args[0] == "--json" {
				document, gotNotice = gotNotice, ""
			}
			var decoded struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(document), &decoded); err != nil {
				t.Fatalf("decode output %q: %v", document, err)
			}
			gotIDs := make([]string, len(decoded.Data))
			for i, row := range decoded.Data {
				gotIDs[i] = row.ID
			}
			if diff := gocmp.Diff(tt.wantIDs, gotIDs); diff != "" {
				t.Errorf("listed IDs (-want +got):\n%s", diff)
			}
			if diff := gocmp.Diff(tt.wantNotice, gotNotice); diff != "" {
				t.Errorf("notice (-want +got):\n%s", diff)
			}
		})
	}
}

func signinTWrite(t *testing.T, file, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}
