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

//go:build process && (darwin || linux)

package cli_test

import (
	"bytes"
	json "encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/zchee/claude-model-gateway/internal/cli"
)

type hookCLITWorld struct {
	root      string
	home      string
	project   string
	stateDir  string
	hostsFile string
	exe       string
	env       map[string]string
}

func hookCLITNewWorld(t *testing.T) *hookCLITWorld {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	project := filepath.Join(root, "project")
	hostsFile := filepath.Join(root, "hosts")
	for _, dir := range []string{home, project} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	return &hookCLITWorld{
		root:      root,
		home:      home,
		project:   project,
		stateDir:  filepath.Join(home, ".claude", "model-gateway"),
		hostsFile: hostsFile,
		exe:       exe,
		env: map[string]string{
			"HOME":                     home,
			"CODEX_GATEWAY_HOSTS_FILE": hostsFile,
		},
	}
}

func (w *hookCLITWorld) process() cli.Process {
	return cli.Process{
		Lookup: func(name string) (string, bool) {
			v, ok := w.env[name]
			return v, ok
		},
		Environ: func() []string {
			out := make([]string, 0, len(w.env))
			for _, k := range slices.Sorted(maps.Keys(w.env)) {
				out = append(out, k+"="+w.env[k])
			}
			return out
		},
		Home:       func() (string, error) { return w.home, nil },
		Cwd:        func() (string, error) { return w.project, nil },
		Executable: func() (string, error) { return w.exe, nil },
	}
}

func (w *hookCLITWorld) run(argv ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := cli.RunProcess(argv, strings.NewReader(""), &stdout, &stderr, w.process())
	return code, stdout.String(), stderr.String()
}

func hookCLITWriteFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

func hookCLITSetupLegacyInstall(t *testing.T, w *hookCLITWorld) (legacyRoot, oldCLI string) {
	t.Helper()
	legacyRoot = filepath.Join(w.root, "legacy-plugin")
	oldCLI = filepath.Join(legacyRoot, "bin", "model-gateway.js")
	hookCLITWriteFile(t, oldCLI, []byte("#!/usr/bin/env node\n"), 0o755)
	hookCLITWriteFile(t, filepath.Join(legacyRoot, ".claude-plugin", "plugin.json"), []byte(`{"name":"model-gateway","version":"0.52.0"}`+"\n"), 0o600)

	type pluginEntry struct {
		Version     string `json:"version"`
		Scope       string `json:"scope"`
		InstallPath string `json:"installPath"`
	}
	regData, err := json.Marshal(struct {
		Plugins map[string][]pluginEntry `json:"plugins"`
	}{
		Plugins: map[string][]pluginEntry{
			"model-gateway@eigenwise-toolshed": {{
				Version:     "0.52.0",
				Scope:       "user",
				InstallPath: legacyRoot,
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	regData = append(regData, '\n')
	hookCLITWriteFile(t, filepath.Join(w.home, ".claude", "plugins", "installed_plugins.json"), regData, 0o600)
	return legacyRoot, oldCLI
}

func TestHookLegacyRegistryCause(t *testing.T) {
	tests := map[string]struct {
		secondRegistry bool
		scope          string
		project        bool
		install        string
		wantStatus     string
		severalRows    bool
		longProject    bool
		wantScope      string
		longInstall    bool
	}{
		"error: an installed user registration still refuses": {
			scope: "user", install: "directory", wantStatus: "is present",
		},
		"error: a project registration in the second registry names its missing install": {
			secondRegistry: true, scope: "project", project: true, wantStatus: "is missing",
		},
		"error: a dangling install link is present even without scope": {
			install: "link", wantStatus: "is present",
		},
		"error: an unobservable install path does not clear a registration": {
			scope: "user", install: "loop", wantStatus: "could not be checked",
		},
		"error: first of six registration rows wins and the stop marker is counted": {
			scope: "local", project: true, wantStatus: "is missing", severalRows: true,
		},
		"error: project path truncates before a split rune and escapes a control character": {
			scope: "project", longProject: true, wantStatus: "is missing",
		},
		"error: unknown scope is quoted and truncated": {
			scope: "unknown\n" + strings.Repeat("x", 256), wantScope: "\"unknown\\n" + strings.Repeat("x", 248) + "\" (truncated)", wantStatus: "is missing",
		},
		"error: managed scope is not quoted": {
			scope: "managed", wantStatus: "is missing",
		},
		"error: install path is truncated for display but checked in full": {
			scope: "user", longInstall: true, wantStatus: "is present",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			w := hookCLITNewWorld(t)
			w.env["CLAUDE_CODE_PLUGIN_CACHE_DIR"] = filepath.Join(w.root, "plugin-cache")
			registry := filepath.Join(w.env["CLAUDE_CODE_PLUGIN_CACHE_DIR"], "installed_plugins.json")
			if tc.secondRegistry {
				hookCLITWriteFile(t, registry, []byte(`{"plugins":{}}`), 0o600)
				registry = filepath.Join(w.home, ".claude", "plugins", "installed_plugins.json")
			}
			installPath := filepath.Join(w.root, "plugin-install")
			if tc.longInstall {
				installPath = filepath.Join(installPath, strings.Repeat("a", 150), strings.Repeat("b", 150), "leaf")
				hookCLITWriteFile(t, installPath, nil, 0o600)
			}
			switch tc.install {
			case "directory":
				if err := os.Mkdir(installPath, 0o700); err != nil {
					t.Fatal(err)
				}
			case "link":
				if err := os.Symlink(filepath.Join(w.root, "missing-target"), installPath); err != nil {
					t.Fatal(err)
				}
			case "loop":
				if err := os.Symlink(installPath, installPath); err != nil {
					t.Fatal(err)
				}
				installPath = filepath.Join(installPath, "child")
			}
			row := map[string]string{"installPath": installPath}
			rowText := "scope not recorded"
			if tc.scope != "" {
				row["scope"] = tc.scope
				rowText = "scope " + tc.scope
				if tc.wantScope != "" {
					rowText = "scope " + tc.wantScope
				}
			}
			if tc.project {
				project := filepath.Join(w.root, `project "name"`)
				row["projectPath"] = project
				rowText += fmt.Sprintf(", project %q", project)
			}
			if tc.longProject {
				prefix := "/project\n" + strings.Repeat("a", 246)
				row["projectPath"] = prefix + "界" + strings.Repeat("b", 742)
				rowText += fmt.Sprintf(", project %q (truncated)", prefix)
			}
			rows := []map[string]string{row}
			if tc.severalRows {
				for i := range 5 {
					rows = append(rows, map[string]string{"scope": "project", "installPath": filepath.Join(w.root, "other", strconv.Itoa(i))})
				}
				hookCLITWriteFile(t, filepath.Join(w.stateDir, "intentionally-stopped.json"), []byte("{}\n"), 0o600)
			}
			data, err := json.Marshal(map[string]any{"plugins": map[string][]map[string]string{"model-gateway@eigenwise-toolshed": rows}})
			if err != nil {
				t.Fatal(err)
			}
			hookCLITWriteFile(t, registry, data, 0o600)

			var stdout, stderr bytes.Buffer
			code := cli.RunProcessContext(t.Context(), []string{"model-gateway", "hook", "session-start"}, nil, &stdout, &stderr, w.process())
			if code != 1 || stdout.Len() != 0 {
				t.Errorf("hook = (%d, %q, %q); want exit 1 and empty stdout", code, stdout.String(), stderr.String())
			}
			installText := strconv.Quote(installPath)
			if tc.longInstall {
				installText = strconv.Quote(installPath[:256]) + " (truncated)"
			}
			cause := legacyRegistryCause(registry, rowText+fmt.Sprintf(", install path %s %s", installText, tc.wantStatus))
			if tc.severalRows {
				cause += legacyMoreCausesHint
			}
			if diff := gocmp.Diff(legacyRefusalWithCause(cause), stderr.String()); diff != "" {
				t.Errorf("stderr (-want +got):\n%s", diff)
			}
		})
	}
}

func TestHookSessionStartCLI(t *testing.T) {
	tests := map[string]struct {
		argv  []string
		setup func(t *testing.T, w *hookCLITWorld)
		check func(t *testing.T, w *hookCLITWorld, code int, stdout, stderr string)
	}{
		"error: legacy home advises keeping the Node plugin": {
			argv: []string{"model-gateway", "hook", "session-start"},
			setup: func(t *testing.T, w *hookCLITWorld) {
				t.Helper()
				hookCLITSetupLegacyInstall(t, w)
			},
			check: func(t *testing.T, w *hookCLITWorld, code int, stdout, stderr string) {
				t.Helper()
				if code != 1 {
					t.Errorf("exit code = %d, want 1", code)
				}
				cause := legacyRegistryCause(filepath.Join(w.home, ".claude", "plugins", "installed_plugins.json"),
					fmt.Sprintf("scope user, install path %q is present", filepath.Join(w.root, "legacy-plugin")))
				if diff := gocmp.Diff(legacyRefusalWithCause(cause), stderr); diff != "" {
					t.Errorf("stderr mismatch (-want +got):\n%s", diff)
				}
				if stdout != "" {
					t.Errorf("stdout = %q, want empty", stdout)
				}
			},
		},
		"error: missing subcommand exits with usage status two": {
			argv: []string{"model-gateway", "hook"},
			check: func(t *testing.T, _ *hookCLITWorld, code int, _, stderr string) {
				t.Helper()
				if code != 2 {
					t.Errorf("exit code = %d, want 2", code)
				}
				if diff := gocmp.Diff("usage: model-gateway hook session-start\n", stderr); diff != "" {
					t.Errorf("stderr mismatch (-want +got):\n%s", diff)
				}
			},
		},
		"error: unknown subcommand exits with usage status two": {
			argv: []string{"model-gateway", "hook", "foo"},
			check: func(t *testing.T, _ *hookCLITWorld, code int, _, stderr string) {
				t.Helper()
				if code != 2 {
					t.Errorf("exit code = %d, want 2", code)
				}
				if diff := gocmp.Diff("usage: model-gateway hook session-start\n", stderr); diff != "" {
					t.Errorf("stderr mismatch (-want +got):\n%s", diff)
				}
			},
		},
		"error: shadow mode refuses hook command": {
			argv: []string{"model-gateway", "hook", "session-start"},
			setup: func(t *testing.T, w *hookCLITWorld) {
				t.Helper()
				w.env["MODEL_GATEWAY_SHADOW"] = "1"
			},
			check: func(t *testing.T, _ *hookCLITWorld, code int, _, stderr string) {
				t.Helper()
				if code != 1 {
					t.Errorf("exit code = %d, want 1", code)
				}
				if diff := gocmp.Diff("model-gateway: command unavailable in shadow mode.\n", stderr); diff != "" {
					t.Errorf("stderr mismatch (-want +got):\n%s", diff)
				}
			},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w := hookCLITNewWorld(t)
			if tt.setup != nil {
				tt.setup(t, w)
			}
			code, stdout, stderr := w.run(tt.argv...)
			tt.check(t, w, code, stdout, stderr)
		})
	}
}

func hookCLITHasExecHook(hooksObj map[string]any, event, command string) bool {
	groups, _ := hooksObj[event].([]any)
	for _, rawGroup := range groups {
		group, _ := rawGroup.(map[string]any)
		items, _ := group["hooks"].([]any)
		for _, rawHook := range items {
			hook, _ := rawHook.(map[string]any)
			cmd, _ := hook["command"].(string)
			args, _ := hook["args"].([]any)
			if cmd == command && len(args) == 1 && args[0] == "readiness-gate" {
				return true
			}
		}
	}
	return false
}
