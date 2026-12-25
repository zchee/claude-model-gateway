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
	"os"
	"strings"
	"testing"

	gocmp "github.com/google/go-cmp/cmp"
)

// TestHelpDoesNotRunCommand checks that a request for a command's help prints the help and never reaches the
// command's handler. The source commands disable Cobra's flag parsing, so a root that leaves -h and --help to Cobra
// runs the command with the flag ignored.
func TestHelpDoesNotRunCommand(t *testing.T) {
	const fixtureHelp = "Usage:\n  model-gateway fixture [flags]\n\nFlags:\n  -h, --help   help for fixture\n"
	tests := map[string]struct {
		args       []string
		wantCalls  int
		wantArgs   []string
		wantStdout string // A fragment stdout must contain; empty when stdout must be empty.
	}{
		// Catches a root that leaves --help to Cobra's flag parsing, which the command disables.
		"success: --help prints the help without running the command": {
			args: []string{"fixture", "--help"}, wantStdout: fixtureHelp,
		},
		"success: -h prints the help without running the command": {
			args: []string{"fixture", "-h"}, wantStdout: fixtureHelp,
		},
		// Catches a check that looks only at the first argument.
		"success: -h after other arguments prints the help": {
			args: []string{"fixture", "--fixture-flag", "value", "-h"}, wantStdout: fixtureHelp,
		},
		// Catches a root whose help command is not registered when the first argument is checked.
		"success: the help command prints the command's help": {
			args: []string{"help", "fixture"}, wantStdout: fixtureHelp,
		},
		// Catches a check that reads arguments after the separator as a request for help.
		"success: --help after the separator reaches the command as an argument": {
			args: []string{"fixture", "--", "--help"}, wantCalls: 1, wantArgs: []string{"--", "--help"},
		},
		// Catches a check that runs for every invocation and so stops an ordinary one.
		"success: an invocation without help runs the command": {
			args: []string{"fixture", "--fixture-flag"}, wantCalls: 1, wantArgs: []string{"--fixture-flag"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var calls int
			var gotArgs []string
			commands := []sourceCommand{{
				name: "fixture", short: "Fixture command", mode: scanNone,
				handle: func(inv invocation) error {
					calls++
					gotArgs = inv.args
					return nil
				},
			}}
			var stdout, stderr bytes.Buffer
			argv := append([]string{"model-gateway"}, tt.args...)
			p := Process{Lookup: testEnv(nil).lookup, Home: testHome}
			if diff := gocmp.Diff(0, runProcess(argv, strings.NewReader(""), &stdout, &stderr, p, commands)); diff != "" {
				t.Errorf("exit status mismatch (-want +got):\n%s", diff)
			}
			if diff := gocmp.Diff(tt.wantCalls, calls); diff != "" {
				t.Errorf("handler calls mismatch (-want +got):\n%s", diff)
			}
			if diff := gocmp.Diff(tt.wantArgs, gotArgs); diff != "" {
				t.Errorf("handler arguments mismatch (-want +got):\n%s", diff)
			}
			switch {
			case tt.wantStdout == "" && stdout.Len() != 0:
				t.Errorf("stdout = %q, want empty", stdout.String())
			case !strings.Contains(stdout.String(), tt.wantStdout):
				t.Errorf("stdout %q does not contain %q", stdout.String(), tt.wantStdout)
			}
			if diff := gocmp.Diff("", stderr.String()); diff != "" {
				t.Errorf("stderr mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestCommandHelpHasNoSideEffects asks the commands that install, start, stop or sign in for their help with a fresh
// home directory. Each prints its help and exits 0, and none of them creates the state directory or any other file:
// before the help check, setup --help performed a real setup and serve-shim --help started the supervisor.
func TestCommandHelpHasNoSideEffects(t *testing.T) {
	tests := map[string]struct {
		args []string
	}{
		"success: setup --help":      {args: []string{"setup", "--help"}},
		"success: setup -h":          {args: []string{"setup", "--preserve-wiring", "-h"}},
		"success: serve-shim --help": {args: []string{"serve-shim", "--help"}},
		"success: serve-worker -h":   {args: []string{"serve-worker", "-h"}},
		"success: start --help":      {args: []string{"start", "--help"}},
		"success: stop --help":       {args: []string{"stop", "--help"}},
		"success: recover --help":    {args: []string{"recover", "--help"}},
		"success: ensure --help":     {args: []string{"ensure", "--quiet", "--help"}},
		"success: login --help":      {args: []string{"login", "--device", "--help"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			var stdout, stderr bytes.Buffer
			argv := append([]string{"model-gateway"}, tt.args...)
			status := Run(argv, strings.NewReader(""), &stdout, &stderr, testEnv(nil).lookup, func() (string, error) { return home, nil })
			if diff := gocmp.Diff(0, status); diff != "" {
				t.Errorf("exit status mismatch (-want +got):\n%s", diff)
			}
			if want := "Usage:\n  model-gateway " + tt.args[0] + " [flags]\n"; !strings.Contains(stdout.String(), want) {
				t.Errorf("stdout %q does not contain the usage line %q", stdout.String(), want)
			}
			if diff := gocmp.Diff("", stderr.String()); diff != "" {
				t.Errorf("stderr mismatch (-want +got):\n%s", diff)
			}
			entries, err := os.ReadDir(home)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				t.Errorf("help created %q under the home directory", entry.Name())
			}
		})
	}
}
