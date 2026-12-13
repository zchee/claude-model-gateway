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

package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/zchee/claude-model-gateway/internal/jsonx"
)

func TestPreviousBinaryHookCommand(t *testing.T) {
	const goHome = "/home/u/.claude/claude-model-gateway"
	previous := strconv.Quote(goHome + "/bin/model-gateway")
	current := strconv.Quote(goHome + "/bin/claude-model-gateway")
	tests := map[string]struct {
		settings string
		want     string
	}{
		"success: readiness hook naming the previous binary": {
			settings: `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":` + previous + `,"args":["readiness-gate"]}]}]}}`,
			want:     goHome + "/bin/model-gateway",
		},
		"success: previous binary with other arguments is still found": {
			settings: `{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":` + previous + `,"args":["status"]}]}]}}`,
			want:     goHome + "/bin/model-gateway",
		},
		"success: hook naming the current binary is not reported": {
			settings: `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":` + current + `,"args":["readiness-gate"]}]}]}}`,
		},
		"success: legacy Node home binary is not the previous Go binary": {
			settings: `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"/home/u/.claude/model-gateway/bin/model-gateway","args":["readiness-gate"]}]}]}}`,
		},
		"success: settings without hooks": {
			settings: `{"env":{}}`,
		},
		"success: malformed hook entries are skipped": {
			settings: `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":7}]},{"hooks":{}}],"Stop":{}}}`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			root, err := jsonx.DecodeWire([]byte(tt.settings))
			if err != nil {
				t.Fatal(err)
			}
			if diff := gocmp.Diff(tt.want, previousBinaryHookCommand(root, goHome)); diff != "" {
				t.Errorf("previousBinaryHookCommand() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestReportPreviousStableBinary(t *testing.T) {
	tests := map[string]struct {
		create func(t *testing.T, path string)
		want   bool
	}{
		"success: a leftover previous binary is reported": {
			create: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: true,
		},
		"success: a link at the previous name is reported without following it": {
			create: func(t *testing.T, path string) {
				if err := os.Symlink(filepath.Join(filepath.Dir(path), "absent"), path); err != nil {
					t.Fatal(err)
				}
			},
			want: true,
		},
		"success: an absent previous binary is silent": {},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			goHome := t.TempDir()
			if err := os.Mkdir(filepath.Join(goHome, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			previous := filepath.Join(goHome, "bin", "model-gateway")
			if tt.create != nil {
				tt.create(t, previous)
			}
			var got []string
			reportPreviousStableBinary(func(format string, args ...any) { got = append(got, fmt.Sprintf(format, args...)) }, goHome)
			var want []string
			if tt.want {
				want = []string{strconv.Quote(previous) + " is a retired compatibility file; you can delete it once no settings file names it."}
			}
			if diff := gocmp.Diff(want, got); diff != "" {
				t.Errorf("reportPreviousStableBinary() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
