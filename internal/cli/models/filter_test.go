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

package models_test

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/zchee/claude-model-gateway/internal/cli/argscan"
	"github.com/zchee/claude-model-gateway/internal/cli/cmdctx"
	"github.com/zchee/claude-model-gateway/internal/cli/models"
	"github.com/zchee/claude-model-gateway/internal/paths"
)

func testCall(t *testing.T, port string, args []string, logBuf, outBuf, errBuf *strings.Builder) cmdctx.Call {
	t.Helper()
	home := t.TempDir()
	env := map[string]string{
		"HOME":               home,
		"USERPROFILE":        home,
		"CODEX_GATEWAY_PORT": port,
	}
	lookup := func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
	homeDir := func() (string, error) { return home, nil }
	workDir := func() (string, error) { return home, nil }
	streams := argscan.Scan(args).Streams(outBuf, errBuf)
	if !argscan.Scan(args).Has("--json") {
		streams.Log = logBuf
	}
	return cmdctx.Call{
		Paths:      paths.New(lookup, homeDir, workDir),
		Lookup:     lookup,
		Environ:    func() []string { return nil },
		Executable: func() (string, error) { return "", errors.New("no executable") },
		Version:    func() string { return "0.0.0-test" },
		Cwd:        workDir,
		Stdin:      strings.NewReader(""),
		ReadInput:  func(context.Context) ([]byte, error) { return nil, io.EOF },
		Streams:    streams,
	}
}

func serverPort(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	return strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
}

func TestModelsArgValidation(t *testing.T) {
	tests := map[string]struct {
		args []string
	}{
		"error: unknown long flag":          {args: []string{"--unknown"}},
		"error: unknown short flag":         {args: []string{"-p"}},
		"error: help flag":                  {args: []string{"--help"}},
		"error: double dash":                {args: []string{"--"}},
		"error: missing provider value":     {args: []string{"--provider"}},
		"error: provider value is a flag":   {args: []string{"--provider", "--json"}},
		"error: empty provider flag value":  {args: []string{"--provider="}},
		"error: empty positional provider":  {args: []string{""}},
		"error: slash alone":                {args: []string{"/"}},
		"error: model id instead of name":   {args: []string{"vllm/Qwen/Qwen3-32B"}},
		"error: two positional providers":   {args: []string{"vertex", "codex"}},
		"error: flag and positional":        {args: []string{"--provider=vertex", "codex"}},
		"error: two provider flags":         {args: []string{"--provider=vertex", "--provider=codex"}},
		"error: json with unknown flag":     {args: []string{"--json", "--unknown"}},
		"error: json with missing provider": {args: []string{"--json", "--provider"}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			var logBuf, outBuf, errBuf strings.Builder
			call := testCall(t, serverPort(t, srv), tt.args, &logBuf, &outBuf, &errBuf)
			status := models.RunArgs(t.Context(), call, tt.args)
			if status != 2 {
				t.Errorf("RunArgs(%q) status = %d, want 2", tt.args, status)
			}
			if hits.Load() != 0 {
				t.Errorf("RunArgs(%q) made %d HTTP requests, want 0", tt.args, hits.Load())
			}
			if logBuf.Len() != 0 {
				t.Errorf("unexpected Log output: %q", logBuf.String())
			}
			if outBuf.Len() != 0 {
				t.Errorf("unexpected Output output: %q", outBuf.String())
			}
			errMsg := errBuf.String()
			if !strings.HasPrefix(errMsg, "model-gateway: ") || !strings.HasSuffix(errMsg, "\n") || strings.Count(errMsg, "\n") != 1 {
				t.Errorf("stderr = %q, want single line with model-gateway: prefix", errMsg)
			}
		})
	}
}

func TestModelsProviderFilter(t *testing.T) {
	const multiProviderBody = `{
  "data": [
    {"id":"claude-sonnet-5-5","display_name":"Claude Sonnet 5.5"},
    {"id":"claude-fable-5-1[1m]","display_name":"Fable 5.1 (previous)"},
    {"id":"claude-kimi-k3","display_name":"Anthropic Kimi"},
    {"id":"claude-gpt-6.1-sol[1m]","display_name":"GPT-6.1-sol (Codex)"},
    {"id":"claude-codex-auto","display_name":"Sidequest Dispatch (Codex)"},
    {"id":"claude-grok-4.7[1m]","display_name":"Grok 4.7"},
    {"id":"claude-grok-4.7-fast[1m]","display_name":"Grok 4.7 fast"},
    {"id":"claude-gemini-4-argon[1m]","display_name":"gemini-4-argon (Vertex AI)"},
    {"id":"claude-vertex/anthropic/fable-5-2[1m]","display_name":"vertex/anthropic/claude-fable-5-2 (Vertex AI)"},
    {"id":"claude-vertex/xai/grok-4.7[1m]","display_name":"vertex/xai/grok-4.7 (Vertex AI)"},
    {"id":"claude-gemini/gemini-4-carbon[1m]","display_name":"gemini/gemini-4-carbon (Gemini API)"},
    {"id":"claude-antigravity/gemini-4-carbon[1m]","display_name":"antigravity/gemini-4-carbon (Antigravity)"},
    {"id":"claude-ollama/gemma4:31b","display_name":"ollama/gemma4:31b (Ollama Cloud)"},
    {"id":"claude-orcarouter/auto","display_name":"orcarouter/auto (OrcaRouter)"},
    {"id":"claude-vllm/Qwen/Qwen3-32B","display_name":"vllm/Qwen/Qwen3-32B (vLLM)"},
    {"id":"claude-glm-5.3","display_name":"glm-5.3 (OpenCode)"},
    {"id":"claude-kimi-k4","display_name":"kimi-k4 (Kimi)"},
    {"id":"claude-cursor-agent","display_name":"cursor-agent (Cursor)"},
    {"id":"claude-muse-spark-1.3[1m]","display_name":"muse-spark-1.3 (Muse)"},
    {"id":"claude-local/gguf","display_name":"local/gguf (Local GGUF)"},
    {"id":"claude-lmstudio/qwen3-coder-30b[1m]","display_name":"lmstudio/qwen3-coder-30b (LM Studio)"},
    {"id":"claude-deepseek-r1","display_name":"deepseek-r1 (Deepseek)"}
  ],
  "has_more": false
}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, multiProviderBody)
	}))
	defer srv.Close()
	port := serverPort(t, srv)

	tests := map[string]struct {
		args    []string
		wantIDs []string
		json    bool
	}{
		"success: anthropic includes native, previous, and collision rows": {
			args:    []string{"anthropic"},
			wantIDs: []string{"claude-sonnet-5-5", "claude-fable-5-1[1m]", "claude-kimi-k3"},
		},
		"success: previous is not treated as a provider": {
			args:    []string{"previous"},
			wantIDs: []string{},
		},
		"success: codex includes gpt and dispatch rows": {
			args:    []string{"codex"},
			wantIDs: []string{"claude-gpt-6.1-sol[1m]", "claude-codex-auto"},
		},
		"success: grok includes native and fast proxy grok rows": {
			args:    []string{"grok"},
			wantIDs: []string{"claude-grok-4.7[1m]", "claude-grok-4.7-fast[1m]"},
		},
		"success: vertex includes bare gemini, renamed fable, and vertex/xai/grok": {
			args:    []string{"vertex"},
			wantIDs: []string{"claude-gemini-4-argon[1m]", "claude-vertex/anthropic/fable-5-2[1m]", "claude-vertex/xai/grok-4.7[1m]"},
		},
		"success: gemini matches only gemini api": {
			args:    []string{"gemini"},
			wantIDs: []string{"claude-gemini/gemini-4-carbon[1m]"},
		},
		"success: a removed provider's row from an older proxy matches by its namespace": {
			args:    []string{"antigravity"},
			wantIDs: []string{"claude-antigravity/gemini-4-carbon[1m]"},
		},
		"success: ollama matches ollama cloud": {
			args:    []string{"ollama"},
			wantIDs: []string{"claude-ollama/gemma4:31b"},
		},
		"success: ollama with trailing slash matches ollama cloud": {
			args:    []string{"ollama/"},
			wantIDs: []string{"claude-ollama/gemma4:31b"},
		},
		"success: orcarouter positional": {
			args:    []string{"orcarouter"},
			wantIDs: []string{"claude-orcarouter/auto"},
		},
		"success: OrcaRouter mixed case": {
			args:    []string{"OrcaRouter"},
			wantIDs: []string{"claude-orcarouter/auto"},
		},
		"success: orcarouter trailing slash": {
			args:    []string{"orcarouter/"},
			wantIDs: []string{"claude-orcarouter/auto"},
		},
		"success: vllm positional": {
			args:    []string{"vllm"},
			wantIDs: []string{"claude-vllm/Qwen/Qwen3-32B"},
		},
		"success: vLLM mixed case": {
			args:    []string{"vLLM"},
			wantIDs: []string{"claude-vllm/Qwen/Qwen3-32B"},
		},
		"success: vllm trailing slash": {
			args:    []string{"vllm/"},
			wantIDs: []string{"claude-vllm/Qwen/Qwen3-32B"},
		},
		"success: vllm equals flag": {
			args:    []string{"--provider=vllm"},
			wantIDs: []string{"claude-vllm/Qwen/Qwen3-32B"},
		},
		"success: vllm separate flag": {
			args:    []string{"--provider", "vllm"},
			wantIDs: []string{"claude-vllm/Qwen/Qwen3-32B"},
		},
		"success: opencode matches opencode row and not anthropic": {
			args:    []string{"opencode"},
			wantIDs: []string{"claude-glm-5.3"},
		},
		"success: kimi matches kimi row": {
			args:    []string{"kimi"},
			wantIDs: []string{"claude-kimi-k4"},
		},
		"success: cursor matches cursor row": {
			args:    []string{"cursor"},
			wantIDs: []string{"claude-cursor-agent"},
		},
		"success: muse matches muse row": {
			args:    []string{"muse"},
			wantIDs: []string{"claude-muse-spark-1.3[1m]"},
		},
		"success: local matches local row": {
			args:    []string{"local"},
			wantIDs: []string{"claude-local/gguf"},
		},
		"success: lmstudio matches lmstudio row": {
			args:    []string{"lmstudio"},
			wantIDs: []string{"claude-lmstudio/qwen3-coder-30b[1m]"},
		},
		"success: dynamic proxy provider": {
			args:    []string{"deepseek"},
			wantIDs: []string{"claude-deepseek-r1"},
		},
		"success: unmatched valid provider yields empty data array": {
			args:    []string{"mistral"},
			wantIDs: []string{},
		},
		"success: json flag routes filtered output to stderr": {
			args:    []string{"--json", "--provider=vertex"},
			wantIDs: []string{"claude-gemini-4-argon[1m]", "claude-vertex/anthropic/fable-5-2[1m]", "claude-vertex/xai/grok-4.7[1m]"},
			json:    true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var logBuf, outBuf, errBuf strings.Builder
			call := testCall(t, port, tt.args, &logBuf, &outBuf, &errBuf)
			status := models.RunArgs(t.Context(), call, tt.args)
			if status != 0 {
				t.Fatalf("RunArgs(%q) status = %d, stderr = %q", tt.args, status, errBuf.String())
			}
			var rendered string
			if tt.json {
				if outBuf.Len() != 0 {
					t.Errorf("stdout with --json = %q, want empty", outBuf.String())
				}
				rendered = errBuf.String()
			} else {
				if errBuf.Len() != 0 {
					t.Errorf("stderr = %q, want empty", errBuf.String())
				}
				rendered = logBuf.String()
			}
			var decoded struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
				HasMore bool `json:"has_more"`
			}
			if err := json.Unmarshal([]byte(rendered), &decoded); err != nil {
				t.Fatalf("decode output %q: %v", rendered, err)
			}
			if decoded.HasMore {
				t.Errorf("has_more = true, want false")
			}
			gotIDs := make([]string, len(decoded.Data))
			for i, row := range decoded.Data {
				gotIDs[i] = row.ID
			}
			if diff := gocmp.Diff(tt.wantIDs, gotIDs); diff != "" {
				t.Errorf("filtered IDs mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestModelsProviderFilterMinimalAndNonListingResponses(t *testing.T) {
	t.Run("success: minimal rows without display_name fall back to prefix, namespace, and policy", func(t *testing.T) {
		const body = `{"data":[{"id":"claude-sonnet-5-5"},{"id":"claude-gpt-6-astra[1m]"},{"id":"claude-grok-4.7[1m]"},{"id":"claude-orcarouter/auto"},{"id":"claude-vllm/Qwen/Qwen3-32B"},{"id":"claude-gemini-4-argon[1m]"},{"id":"claude-muse-spark-1.3[1m]"}],"has_more":false}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		}))
		defer srv.Close()
		port := serverPort(t, srv)

		want := map[string][]string{
			"anthropic":  {"claude-sonnet-5-5"},
			"codex":      {"claude-gpt-6-astra[1m]"},
			"grok":       {"claude-grok-4.7[1m]"},
			"orcarouter": {"claude-orcarouter/auto"},
			"vllm":       {"claude-vllm/Qwen/Qwen3-32B"},
			"vertex":     {"claude-gemini-4-argon[1m]"},
			"muse":       {"claude-muse-spark-1.3[1m]"},
		}
		for provider, wantIDs := range want {
			var logBuf, outBuf, errBuf strings.Builder
			args := []string{"--provider=" + provider}
			call := testCall(t, port, args, &logBuf, &outBuf, &errBuf)
			if status := models.RunArgs(t.Context(), call, args); status != 0 {
				t.Fatalf("RunArgs(%q) = %d, stderr %q", args, status, errBuf.String())
			}
			var decoded struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(logBuf.String()), &decoded); err != nil {
				t.Fatalf("unmarshal %q: %v", logBuf.String(), err)
			}
			var gotIDs []string
			for _, row := range decoded.Data {
				gotIDs = append(gotIDs, row.ID)
			}
			if diff := gocmp.Diff(wantIDs, gotIDs); diff != "" {
				t.Errorf("%s mismatch (-want +got):\n%s", provider, diff)
			}
		}
	})

	for name, body := range map[string]string{
		"error: object without data":  `{"error":"starting"}`,
		"error: null document":        `null`,
		"error: data field is null":   `{"data":null}`,
		"error: top-level array":      `[{"id":"claude-sonnet-5-5"}]`,
		"error: data field is string": `{"data":"bad"}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, body)
			}))
			defer srv.Close()

			var logBuf, outBuf, errBuf strings.Builder
			args := []string{"vertex"}
			call := testCall(t, serverPort(t, srv), args, &logBuf, &outBuf, &errBuf)
			if status := models.RunArgs(t.Context(), call, args); status != 1 {
				t.Errorf("status = %d, want 1", status)
			}
			if logBuf.Len() != 0 {
				t.Errorf("Log = %q, want empty", logBuf.String())
			}
			wantErr := "model-gateway: shim /v1/models response has no data array\n"
			if diff := gocmp.Diff(wantErr, errBuf.String()); diff != "" {
				t.Errorf("stderr mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
