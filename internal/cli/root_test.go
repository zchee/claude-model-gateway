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

package cli

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/zchee/claude-model-gateway/internal/cli/argscan"
	"github.com/zchee/claude-model-gateway/internal/cli/version"
)

const sandboxHome = "sandbox-home"

type testEnv map[string]string

func (e testEnv) lookup(key string) (string, bool) {
	value, ok := e[key]
	return value, ok
}

func testHome() (string, error) {
	return sandboxHome, nil
}

func TestSourceCommandsWired(t *testing.T) {
	commands := sourceCommands()
	if len(commands) != 16 {
		t.Fatalf("sourceCommands count = %d, want 16", len(commands))
	}
	for _, spec := range commands {
		if spec.handle == nil {
			t.Errorf("command %q has nil handler", spec.name)
		}
	}
}

func TestSourceInvocations(t *testing.T) {
	commonArgs := []string{
		"--unknown-before", "enable", "--unknown-after", "--", "--preserve-wiring", "--device",
		"--quiet", "--json", "--refresh=true", "--write-project", "--mode", "--remove=", "--confirm", "--show-mode",
	}
	tests := map[string]struct {
		command  string
		args     []string
		wantScan *commandScan
	}{
		"success: setup": {command: "setup", wantScan: &commandScan{present: map[string]bool{"--preserve-wiring": true}}},
		"success: login": {command: "login", wantScan: &commandScan{present: map[string]bool{"--device": true}}},
		"success: start": {command: "start", wantScan: &commandScan{}},
		"success: stop":  {command: "stop", wantScan: &commandScan{}},
		"success: ensure": {
			command: "ensure", wantScan: &commandScan{present: map[string]bool{"--quiet": true}},
		},
		"success: recover":        {command: "recover", wantScan: &commandScan{}},
		"success: readiness-gate": {command: "readiness-gate"},
		"success: status":         {command: "status", wantScan: &commandScan{}},
		"success: models":         {command: "models", wantScan: &commandScan{}},
		"success: catalog": {
			command: "catalog", wantScan: &commandScan{present: map[string]bool{"--json": true, "--refresh": false}},
		},
		"success: pin": {
			command: "pin", args: []string{"--unknown-before", "start", "--opus", "--json", "--unknown-after", "end", "--fable"},
			wantScan: &commandScan{
				pairOptions: []string{"--opus", "--sonnet", "--fable"},
				pairs: []argscan.Pair{
					{Option: "--unknown-before", Value: "start", HasValue: true},
					{Option: "--opus", Value: "--json", HasValue: true},
					{Option: "--unknown-after", Value: "end", HasValue: true},
					{Option: "--fable"},
				},
			},
		},
		"success: context-window": {
			command: "context-window",
			args:    []string{"--unknown-before", "", "--codex", "--json", "--grok-compact-at", "cap", "--unknown-after", "end", "--claude"},
			wantScan: &commandScan{
				pairOptions: []string{"--claude", "--codex", "--grok", "--codex-compact-at", "--grok-compact-at"},
				pairs: []argscan.Pair{
					{Option: "--unknown-before", HasValue: true},
					{Option: "--codex", Value: "--json", HasValue: true},
					{Option: "--grok-compact-at", Value: "cap", HasValue: true},
					{Option: "--unknown-after", Value: "end", HasValue: true},
					{Option: "--claude"},
				},
			},
		},
		"success: env": {
			command: "env", wantScan: &commandScan{present: map[string]bool{
				"--reconcile": false, "--remove": false, "--write-project": true, "--write-user": false, "--mode": true, "--show-mode": true,
			}},
		},
		"success: doctor":       {command: "doctor", wantScan: &commandScan{}},
		"success: serve-shim":   {command: "serve-shim", wantScan: &commandScan{}},
		"success: serve-worker": {command: "serve-worker", wantScan: &commandScan{}},
	}
	if got := len(sourceCommands()); got != len(tests) {
		t.Fatalf("command count: got %d, want %d", got, len(tests))
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			args := tt.args
			if args == nil {
				args = commonArgs
			}
			const input = `{"hook_event_name":"UserPromptSubmit"}`
			stdin := strings.NewReader(input)
			var stdout, stderr bytes.Buffer
			commands := sourceCommands()
			var calls int
			for i := range commands {
				if commands[i].name != tt.command {
					continue
				}
				commands[i].handle = func(call invocation) error {
					calls++
					if call.name != tt.command {
						t.Errorf("name: got %q, want %q", call.name, tt.command)
					}
					if diff := gocmp.Diff(tt.wantScan, call.scan, gocmp.AllowUnexported(commandScan{})); diff != "" {
						t.Errorf("scan mismatch (-want +got):\n%s", diff)
					}
					if call.stdin != stdin {
						t.Fatal("handler did not receive the input reader")
					}
					if got, err := io.ReadAll(call.stdin); err != nil || string(got) != input {
						t.Errorf("input: got %q, err %v; want %q", got, err, input)
					}
					if got, ok := call.lookup("fixture"); !ok || got != "value" {
						t.Errorf("lookup: got %q, %t; want value, true", got, ok)
					}
					if got, err := call.home(); err != nil || got != sandboxHome {
						t.Errorf("home: got %q, err %v; want %q", got, err, sandboxHome)
					}
					_, _ = io.WriteString(call.streams.Log, "report\n")
					_, _ = io.WriteString(call.streams.Output, "{}\n")
					_, _ = io.WriteString(call.streams.Error, "diagnostic\n")
					return nil
				}
			}
			argv := slices.Concat([]string{"model-gateway", tt.command}, args)
			if status := run(argv, stdin, &stdout, &stderr, testEnv{"fixture": "value"}.lookup, testHome, commands); status != 0 || calls != 1 {
				t.Fatalf("dispatch: got status %d, %d calls; want status 0, one call; stderr %q", status, calls, stderr.String())
			}
			wantOut, wantErr := "{}\n", "report\ndiagnostic\n"
			if tt.wantScan == nil {
				wantOut, wantErr = "report\n{}\n", "diagnostic\n"
			}
			if diff := gocmp.Diff(wantOut, stdout.String()); diff != "" {
				t.Errorf("stdout mismatch (-want +got):\n%s", diff)
			}
			if diff := gocmp.Diff(wantErr, stderr.String()); diff != "" {
				t.Errorf("stderr mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRoutingUnknownCliOption(t *testing.T) {
	for command, flag := range map[string]string{
		"setup": "--preserve-wiring", "login": "--device", "ensure": "--quiet", "catalog": "--refresh", "env": "--write-project",
	} {
		t.Run(command, func(t *testing.T) {
			scan := func(t *testing.T, args []string) *commandScan {
				t.Helper()
				commands := sourceCommands()
				var got *commandScan
				var calls int
				for i := range commands {
					if commands[i].name == command {
						commands[i].handle = func(call invocation) error {
							calls++
							got = call.scan
							return nil
						}
						break
					}
				}
				argv := slices.Concat([]string{"model-gateway", command}, args)
				var stderr bytes.Buffer
				if status := run(argv, strings.NewReader(""), io.Discard, &stderr, testEnv(nil).lookup, testHome, commands); status != 0 || calls != 1 || got == nil {
					t.Fatalf("dispatch %q: got status %d, %d calls, scan %+v; want status 0, one call and a scan; stderr %q", argv, status, calls, got, stderr.String())
				}
				return got
			}
			tests := map[string]struct {
				args    []string
				control []string
			}{
				"success: unknown flag alone":      {args: []string{"--unknown"}},
				"success: before known flag":       {args: []string{"--unknown", flag}, control: []string{flag}},
				"success: after known flag":        {args: []string{flag, "--unknown"}, control: []string{flag}},
				"success: unknown flag with value": {args: []string{"--unknown=value", flag}, control: []string{flag}},
				"success: after double dash":       {args: []string{"--", "--unknown", flag}, control: []string{"--", flag}},
			}
			for name, tt := range tests {
				t.Run(name, func(t *testing.T) {
					want := scan(t, tt.control)
					if wantKnown := slices.Contains(tt.control, flag); want.present[flag] != wantKnown {
						t.Fatalf("control scan for %q: got %t, want %t", flag, want.present[flag], wantKnown)
					}
					if diff := gocmp.Diff(want, scan(t, tt.args), gocmp.AllowUnexported(commandScan{})); diff != "" {
						t.Errorf("scan mismatch (-control +unknown flag):\n%s", diff)
					}
				})
			}
		})
	}
}

func TestRunCompletions(t *testing.T) {
	tests := map[string]struct {
		args       []string
		wantStatus int
		wantError  string
		wantLine   string
	}{
		"success: bash for stable name": {
			args:     []string{"model-gateway", "completions", "bash"},
			wantLine: "    complete -o default -F __start_model-gateway model-gateway",
		},
		"success: bash for go install name": {
			args:     []string{"claude-model-gateway", "completions", "bash"},
			wantLine: "    complete -o default -F __start_claude-model-gateway claude-model-gateway",
		},
		"success: zsh for stable name": {
			args:     []string{"model-gateway", "completions", "zsh"},
			wantLine: "compdef _model-gateway model-gateway",
		},
		"success: zsh for go install name": {
			args:     []string{"claude-model-gateway", "completions", "zsh"},
			wantLine: "compdef _claude-model-gateway claude-model-gateway",
		},
		"success: fish for stable name": {
			args:     []string{"model-gateway", "completions", "fish"},
			wantLine: `complete -c model-gateway -n 'not __model_gateway_requires_order_preservation && __model_gateway_prepare_completions' -f -a '$__model_gateway_comp_results'`,
		},
		"success: fish for go install name": {
			args:     []string{"claude-model-gateway", "completions", "fish"},
			wantLine: `complete -c claude-model-gateway -n 'not __claude_model_gateway_requires_order_preservation && __claude_model_gateway_prepare_completions' -f -a '$__claude_model_gateway_comp_results'`,
		},
		"success: powershell for stable name": {
			args:     []string{"model-gateway", "completions", "powershell"},
			wantLine: `Register-ArgumentCompleter -CommandName 'model-gateway' -ScriptBlock ${__model_gatewayCompleterBlock}`,
		},
		"success: powershell for go install name": {
			args:     []string{"claude-model-gateway", "completions", "powershell"},
			wantLine: `Register-ArgumentCompleter -CommandName 'claude-model-gateway' -ScriptBlock ${__claude_model_gatewayCompleterBlock}`,
		},
		"error: unknown shell": {
			args:       []string{"model-gateway", "completions", "unknown"},
			wantStatus: 1,
			wantError:  "model-gateway: unsupported shell \"unknown\"\n",
		},
		"error: missing shell": {
			args:       []string{"claude-model-gateway", "completions"},
			wantStatus: 1,
			wantError:  "model-gateway: accepts 1 arg(s), received 0\n",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var stdin, stdout, stderr bytes.Buffer
			got := Run(tt.args, &stdin, &stdout, &stderr, testEnv(nil).lookup, testHome)
			if diff := gocmp.Diff(tt.wantStatus, got); diff != "" {
				t.Errorf("exit status mismatch (-want +got):\n%s", diff)
			}
			if diff := gocmp.Diff(tt.wantError, stderr.String()); diff != "" {
				t.Errorf("stderr mismatch (-want +got):\n%s", diff)
			}
			if tt.wantLine != "" {
				for line := range strings.SplitSeq(stdout.String(), "\n") {
					if line == tt.wantLine {
						return
					}
				}
				t.Errorf("stdout does not contain the registration line %q", tt.wantLine)
			} else if diff := gocmp.Diff("", stdout.String()); diff != "" {
				t.Errorf("stdout mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRunCompletionRequests(t *testing.T) {
	tests := map[string]struct {
		command       string
		noDescription bool
	}{
		"success: Cobra completion with optional descriptions": {command: "__complete"},
		"success: Cobra completion without descriptions":       {command: "__completeNoDesc", noDescription: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			args := []string{"model-gateway", tt.command, "set"}
			if status := Run(args, strings.NewReader(""), &stdout, &stderr, testEnv(nil).lookup, testHome); status != 0 {
				t.Fatalf("completion status: got %d, want 0; stderr %q", status, stderr.String())
			}
			line, directive, _ := strings.Cut(stdout.String(), "\n")
			if choice, _, described := strings.Cut(line, "\t"); choice != "setup" || (tt.noDescription && described) {
				t.Errorf("unexpected completion candidate %q", line)
			}
			if diff := gocmp.Diff(":4\n", directive); diff != "" {
				t.Errorf("completion directive mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRunModelsCompletion(t *testing.T) {
	tests := map[string]struct {
		args           []string
		noDescription  bool
		wantCandidates []string
		wantAbsent     []string
	}{
		"success: empty arg completes all providers": {
			args:           []string{"models", ""},
			wantCandidates: []string{"anthropic\tAnthropic", "vertex\tVertex AI", "vllm\tvLLM"},
		},
		"success: prefix v completes vertex and vllm": {
			args:           []string{"models", "v"},
			wantCandidates: []string{"vertex\tVertex AI", "vllm\tvLLM"},
			wantAbsent:     []string{"codex"},
		},
		"success: dash prefix completes flags": {
			args:           []string{"models", "--"},
			wantCandidates: []string{"--provider\tFilter models by provider", "--json\tRoute log output to stderr", "--all\tInclude providers that are not signed in"},
		},
		"success: provider flag value completes providers": {
			args:           []string{"models", "--provider", "v"},
			wantCandidates: []string{"vertex\tVertex AI", "vllm\tvLLM"},
			wantAbsent:     []string{"codex"},
		},
		"success: provider equals value completes providers": {
			args:           []string{"models", "--provider=v"},
			wantCandidates: []string{"--provider=vertex\tVertex AI", "--provider=vllm\tvLLM"},
			wantAbsent:     []string{"--provider=codex"},
		},
		"success: second positional completes nothing": {
			args:       []string{"models", "vertex", ""},
			wantAbsent: []string{"codex", "vertex", "--provider"},
		},
		"success: no description strips tab descriptions": {
			args:           []string{"models", "v"},
			noDescription:  true,
			wantCandidates: []string{"vertex", "vllm"},
			wantAbsent:     []string{"\t"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			compCmd := "__complete"
			if tt.noDescription {
				compCmd = "__completeNoDesc"
			}
			var stdout, stderr bytes.Buffer
			argv := slices.Concat([]string{"model-gateway", compCmd}, tt.args)
			if status := Run(argv, strings.NewReader(""), &stdout, &stderr, testEnv(nil).lookup, testHome); status != 0 {
				t.Fatalf("completion status = %d, stderr %q", status, stderr.String())
			}
			out := stdout.String()
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			if len(lines) == 0 {
				t.Fatalf("empty completion output")
			}
			directive := lines[len(lines)-1]
			if diff := gocmp.Diff(":4", directive); diff != "" {
				t.Errorf("completion directive mismatch (-want +got):\n%s", diff)
			}
			body := strings.Join(lines[:len(lines)-1], "\n")
			for _, want := range tt.wantCandidates {
				if !strings.Contains(body, want) {
					t.Errorf("completion output %q missing %q", body, want)
				}
			}
			for _, unwanted := range tt.wantAbsent {
				if strings.Contains(body, unwanted) {
					t.Errorf("completion output %q unexpectedly contained %q", body, unwanted)
				}
			}
		})
	}
}

func TestRunModelsInvalidArgs(t *testing.T) {
	tests := map[string]struct {
		args []string
	}{
		"error: unknown flag":      {args: []string{"--unknown"}},
		"error: missing value":     {args: []string{"--provider"}},
		"error: two providers":     {args: []string{"vertex", "codex"}},
		"error: invalid provider":  {args: []string{"vllm/Qwen/Qwen3-32B"}},
		"error: flag plus pos arg": {args: []string{"--provider=vertex", "codex"}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var stdin, stdout, stderr bytes.Buffer
			argv := slices.Concat([]string{"claude-model-gateway", "models"}, tt.args)
			got := Run(argv, &stdin, &stdout, &stderr, testEnv(nil).lookup, testHome)
			if got != 2 {
				t.Errorf("Run(%v) status = %d, want 2", argv, got)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}
			if !strings.HasPrefix(stderr.String(), "model-gateway: ") {
				t.Errorf("stderr = %q, want model-gateway: prefix", stderr.String())
			}
		})
	}
}

func TestRunVersion(t *testing.T) {
	tests := map[string]struct {
		program   string
		wantError string
	}{
		"error: extra argument with stable name": {
			program:   "model-gateway",
			wantError: "model-gateway: unknown command \"extra\" for \"model-gateway version\"\n",
		},
		"error: extra argument with go install name": {
			program:   "claude-model-gateway",
			wantError: "model-gateway: unknown command \"extra\" for \"claude-model-gateway version\"\n",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var stdin, stdout, stderr bytes.Buffer
			if diff := gocmp.Diff(1, Run([]string{tt.program, "version", "extra"}, &stdin, &stdout, &stderr, testEnv(nil).lookup, testHome)); diff != "" {
				t.Errorf("exit status mismatch (-want +got):\n%s", diff)
			}
			if diff := gocmp.Diff("", stdout.String()); diff != "" {
				t.Errorf("stdout mismatch (-want +got):\n%s", diff)
			}
			if diff := gocmp.Diff(tt.wantError, stderr.String()); diff != "" {
				t.Errorf("stderr mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestRunProcessWithoutLookups runs commands with a zero Process, which supplies none of the process facts. A command
// that needs a missing fact fails with exit status 1 and one diagnostic line on stderr, never with a panic.
func TestRunProcessWithoutLookups(t *testing.T) {
	tests := map[string]struct {
		args       []string
		wantStatus int
		wantStdout string
		// wantStderr, when set, is a fragment of the one diagnostic line stderr must hold; otherwise stderr is empty.
		wantStderr string
	}{
		"success: version": {args: []string{"model-gateway", "version"}, wantStdout: version.String() + "\n"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			// The panic is recovered here so that it fails this case instead of ending the package's test binary.
			status, panicked := func() (status int, panicked any) {
				defer func() { panicked = recover() }()
				return RunProcess(tt.args, strings.NewReader(""), &stdout, &stderr, Process{}), nil
			}()
			if panicked != nil {
				t.Fatalf("RunProcess panicked with a zero Process: %v", panicked)
			}
			if diff := gocmp.Diff(tt.wantStatus, status); diff != "" {
				t.Errorf("exit status mismatch (-want +got):\n%s", diff)
			}
			if diff := gocmp.Diff(tt.wantStdout, stdout.String()); diff != "" {
				t.Errorf("stdout mismatch (-want +got):\n%s", diff)
			}
			if tt.wantStderr == "" {
				if diff := gocmp.Diff("", stderr.String()); diff != "" {
					t.Errorf("stderr mismatch (-want +got):\n%s", diff)
				}
				return
			}
			const prefix = "model-gateway: "
			line, complete := strings.CutSuffix(stderr.String(), "\n")
			switch {
			case !complete || strings.Contains(line, "\n"):
				t.Errorf("stderr %q is not exactly one complete line", stderr.String())
			case !strings.HasPrefix(line, prefix) || strings.Count(line, "model-gateway:") != 1:
				t.Errorf("stderr line %q does not carry the %q prefix exactly once, at its start", line, prefix)
			case !strings.Contains(line, tt.wantStderr):
				t.Errorf("stderr line %q does not carry the diagnostic %q", line, tt.wantStderr)
			}
		})
	}
}
