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

//go:build process && (linux || darwin)

package doctor_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func docCliTHostsBlockRemedy(hostsFile string) string {
	return "model-gateway: ERROR: Node-managed hosts block in " + hostsFile + "; remove the marked block by hand."
}

func docCliTLegacyFileRemedy(file, state, scope string) string {
	return "model-gateway: ERROR: legacy ANTHROPIC_BASE_URL in " + file + " [" + state + "]; use env --write-" + scope + " to replace it with the default URL, or env --remove to clear owned wiring."
}

const docCliTLegacyProcessRemedy = "model-gateway: ERROR: legacy ANTHROPIC_BASE_URL in process env; unset or correct it in your shell before relaunching."

// docLstTHeadHostsUnreadable is the head of the record of a hosts file doctor cannot read.
const docLstTHeadHostsUnreadable = "model-gateway: ERROR: cannot read hosts file "

// TestDoctorLegacyMatrix verifies all four legacy combinations with otherwise healthy fixtures,
// unreadable hosts/settings precedence unknown reporting, shadowed and registered-project URLs,
// non-mistaking of legacy URL for readiness, exit status, and zero writes to hosts, settings,
// or registry files. Each expected stderr record is a whole line, in order; an absent finding
// is the absence of every record that starts with its head.
func TestDoctorLegacyMatrix(t *testing.T) {
	hostsWithBlock := strings.Join([]string{
		"127.0.0.1 localhost",
		docCliTHostsStart,
		"127.0.0.1 api.anthropic.com",
		docCliTHostsEnd,
		"",
	}, "\n")

	tests := map[string]struct {
		opts docCliTOptions
		// setup returns further tracked files, the complete stderr lines in their order, and the heads of the
		// stderr records that must not be printed at all.
		setup    func(t *testing.T, f *docCliTFixture) (extraTracked, wantErrLines, forbidErrHeads []string)
		wantCode int
		// wantLogLines are complete report lines.
		wantLogLines []string
		// forbidErrLines are complete stderr lines that must not be printed.
		forbidErrLines func(f *docCliTFixture) []string
	}{
		"success: neither hosts block nor legacy URL with healthy wiring exits zero": {
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				docCliTWriteFile(t, f.localSettingsPath(), docCliTSettingsJSON(f.defaultURL()), 0o600)
				return nil, nil, []string{docLstTHeadHosts, docLstTHeadURL}
			},
			wantCode: 0,
		},
		"success: missing hosts override with healthy wiring exits zero without host fallback": {
			opts: docCliTOptions{omitHosts: true},
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				docCliTWriteFile(t, f.localSettingsPath(), docCliTSettingsJSON(f.defaultURL()), 0o600)
				return nil, nil, []string{docLstTHeadHosts, docLstTHeadHostsUnreadable}
			},
			wantCode: 0,
		},
		"error: hosts block only triggers independent remedy and exits one": {
			opts: docCliTOptions{hostsContent: hostsWithBlock},
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				docCliTWriteFile(t, f.localSettingsPath(), docCliTSettingsJSON(f.defaultURL()), 0o600)
				return nil, []string{docCliTHostsBlockRemedy(f.hostsFile)}, []string{docLstTHeadURL}
			},
			wantCode: 1,
		},
		"error: legacy URL only triggers independent remedy and exits one": {
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				docCliTWriteFile(t, f.localSettingsPath(), docCliTSettingsJSON(docCliTLegacyURL), 0o600)
				return nil, []string{docCliTLegacyFileRemedy(f.localSettingsPath(), "effective", "project")}, []string{docLstTHeadHosts}
			},
			wantCode: 1,
		},
		"error: hosts block and legacy URL together print both independent remedies in order": {
			opts: docCliTOptions{hostsContent: hostsWithBlock},
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				docCliTWriteFile(t, f.userSettingsPath(), docCliTSettingsJSON(docCliTLegacyURL), 0o600)
				return nil, []string{
					docCliTHostsBlockRemedy(f.hostsFile),
					docCliTLegacyFileRemedy(f.userSettingsPath(), "effective", "user"),
				}, nil
			},
			wantCode: 1,
		},
		"error: unreadable hosts override keeps healthy wiring and reports hosts read error": {
			opts: docCliTOptions{hostsIsDir: true},
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				docCliTWriteFile(t, f.localSettingsPath(), docCliTSettingsJSON(f.defaultURL()), 0o600)
				return nil, []string{
					"model-gateway: ERROR: cannot read hosts file " + f.hostsFile + ".",
				}, []string{docLstTHeadHosts, docLstTHeadURL}
			},
			wantCode: 1,
		},
		"error: unreadable higher-precedence file above shared legacy URL uses precedence unknown": {
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				if err := os.MkdirAll(f.localSettingsPath(), 0o700); err != nil {
					t.Fatalf("mkdir unreadable local settings: %v", err)
				}
				docCliTWriteFile(t, f.sharedSettingsPath(), docCliTSettingsJSON(docCliTLegacyURL), 0o600)
				return nil, []string{
					"model-gateway: ERROR: cannot inspect gateway wiring in " + f.localSettingsPath() + ".",
					docCliTLegacyFileRemedy(f.sharedSettingsPath(), "precedence unknown", "project"),
				}, nil
			},
			wantCode: 1,
			// The shared file's URL must not be reported as the effective definition.
			forbidErrLines: func(f *docCliTFixture) []string {
				return []string{docCliTLegacyFileRemedy(f.sharedSettingsPath(), "effective", "project")}
			},
		},
		"error: shadowed current and registered-project legacy URLs report separate remedies": {
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				otherProject := filepath.Join(f.root, "other-project")
				otherShared := filepath.Join(otherProject, ".claude", "settings.json")
				docCliTWriteFile(t, f.localSettingsPath(), docCliTSettingsJSON(f.defaultURL()), 0o600)
				docCliTWriteFile(t, f.sharedSettingsPath(), docCliTSettingsJSON(docCliTLegacyURL), 0o600)
				docCliTWriteFile(t, otherShared, docCliTSettingsJSON(docCliTLegacyURL), 0o600)
				docCliTWriteFile(t, f.registryPath(), fmt.Sprintf(`{"projects":[%q]}`+"\n", otherProject), 0o600)
				return []string{otherShared}, []string{
					docCliTLegacyFileRemedy(f.sharedSettingsPath(), "shadowed", "project"),
					docCliTLegacyFileRemedy(otherShared, "effective", "project"),
				}, nil
			},
			wantCode: 1,
		},
		"error: process env legacy URL prints process remedy": {
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				f.env["ANTHROPIC_BASE_URL"] = docCliTLegacyURL
				return nil, []string{docCliTLegacyProcessRemedy}, nil
			},
			wantCode: 1,
		},
		"error: legacy URL with down shim reports both readiness and legacy error without mistaking legacy for ready": {
			opts: docCliTOptions{
				listingHealthBody: `{"ok":false,"version":"1.2.3","models":0,"proxyRecovery":true}`,
			},
			setup: func(t *testing.T, f *docCliTFixture) ([]string, []string, []string) {
				docCliTWriteFile(t, f.localSettingsPath(), docCliTSettingsJSON(docCliTLegacyURL), 0o600)
				return nil, []string{docCliTLegacyFileRemedy(f.localSettingsPath(), "effective", "project")}, nil
			},
			wantCode:     1,
			wantLogLines: []string{"Codex readiness: shim-down"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := docCliTNewFixture(t, tt.opts)
			extraTracked, wantErrLines, forbidErrHeads := tt.setup(t, f)

			tracked := append([]string{
				f.hostsFile,
				f.localSettingsPath(),
				f.sharedSettingsPath(),
				f.userSettingsPath(),
				f.registryPath(),
			}, extraTracked...)
			before := docCliTTakeSnaps(t, tracked...)

			code, ok := docCliTRun(t, t.Context(), f.call())
			if !ok {
				return
			}
			docCliTAssertSnapsUnchanged(t, before)

			if got := f.output.String(); got != "" {
				t.Errorf("unexpected direct output %q, want empty", got)
			}

			res := docLstTResult{code: code, log: f.log.String(), errs: f.errs.String()}
			e := docLstTExpect{code: tt.wantCode}.with(docLstTLog, tt.wantLogLines...)
			errLines := res.lines(docLstTErr)
			last := -1
			for _, want := range wantErrLines {
				i := slices.Index(errLines, want)
				switch {
				case i < 0:
					t.Errorf("stderr lacks the line %q\ngot stderr:\n%s", want, res.errs)
				case i <= last:
					t.Errorf("stderr line %q is out of the expected order (line %d, after line %d)\ngot stderr:\n%s", want, i, last, res.errs)
				default:
					last = i
				}
				if strings.HasPrefix(want, docLstTHeadHosts) {
					e = e.also(docLstTExact("managed hosts finding", docLstTHeadHosts, docLstTErr, 1, want))
				}
			}
			for _, head := range forbidErrHeads {
				e = e.also(docLstTNone("finding "+strconv.Quote(head), head, docLstTErr))
			}
			if tt.forbidErrLines != nil {
				for _, l := range tt.forbidErrLines(f) {
					e.absent = append(e.absent, docLstTLine{docLstTErr, l})
				}
			}
			docLstTAssert(t, res, e)
		})
	}
}

// TestDoctorListenerApplicability walks the doctor's applicability table: each kind of public holder, put on the port
// as a real process. Only a proven legacy Node listener changes doctor's result: sampled on the very port it holds (the
// worker port unset or equal to the public port), it waives the two installed-Go comparisons and only those two. Its
// remedies keep the Node plugin in use; no line advises a Go-writing command. Where both comparisons are not
// applicable neither gives a verdict, PASS or FAIL. An owned supervisor, another install, an unidentified holder, an
// inconclusive sample and a vacant port are judged as today, with today's remedies: the source's failure conditions
// and the legacy findings decide. Doctor leaves the home unchanged in every cell.
//
// The row with a current version and a listing matching the policy passes on the Node listener. The cell with an
// unidentified occupant is the stock fixture of the other doctor tables with healthy wiring: it passes as those tables
// expect.
func TestDoctorListenerApplicability(t *testing.T) {
	tests := map[string]struct {
		scene docLstTScene
		want  docLstTCell
	}{
		"success: legacy node sampled on its own listener waives only the two go comparisons": {
			scene: docLstTSceneOf(docLstTNodeSame),
			want:  docLstTCell{code: 0, node: true, waived: true},
		},
		"success: current legacy node matching the policy passes": {
			scene: docLstTScene{kind: docLstTNodeSame, health: docLstTCurrentHealth, models: docLstTMatchingListing},
			want:  docLstTCell{code: 0, node: true, waived: true},
		},
		"success: legacy node answering ready without a version waives the version comparison": {
			scene: docLstTScene{kind: docLstTNodeSame, health: docLstTVersionlessHealth, models: docLstTMatchingListing},
			want:  docLstTCell{code: 0, node: true, waived: true},
		},
		"success: legacy node whose worker port is its public port waives only the two go comparisons": {
			scene: docLstTSceneOf(docLstTNodeSameWorker),
			want:  docLstTCell{code: 0, node: true, waived: true},
		},
		"error: legacy node with an uncorrelated listing keeps the go comparisons": {
			scene: docLstTSceneOf(docLstTNodeSplit),
			want:  docLstTCell{code: 1, node: true, versionFail: true, policyFail: true, splitNote: true},
		},
		"success: ready owned supervisor passes": {
			scene: docLstTSceneOf(docLstTGoReady),
			want:  docLstTCell{code: 0},
		},
		"error: owned supervisor answering ready without a version fails with today's remedy": {
			scene: docLstTScene{kind: docLstTGoReady, health: docLstTVersionlessHealth},
			want:  docLstTCell{code: 1, versionFail: true, ensure: docLstTEnsureRequired},
		},
		"error: stale owned supervisor fails with today's remedy": {
			scene: docLstTSceneOf(docLstTGoStale),
			want:  docLstTCell{code: 1, versionFail: true, policyFail: true, ensure: docLstTEnsureRequired},
		},
		"error: starting owned supervisor fails with today's remedy": {
			scene: docLstTSceneOf(docLstTGoStarting),
			want:  docLstTCell{code: 1, ensure: docLstTEnsureRequired},
		},
		"success: another install on the public port with a ready listing passes as today": {
			scene: docLstTSceneOf(docLstTForeign),
			want:  docLstTCell{code: 0, holderNamed: true},
		},
		"success: unidentified occupant of the stock fixture's public port with healthy wiring passes as today": {
			scene: docLstTSceneOf(docLstTUnknown),
			want:  docLstTCell{code: 0, holderNamed: true},
		},
		"error: inconclusive sample of a node listener gets no exemption": {
			scene: docLstTSceneOf(docLstTInconclusive),
			want:  docLstTCell{code: 1, versionFail: true, policyFail: true, ensure: docLstTEnsureRequired},
		},
		"error: vacant public port fails with today's remedy": {
			scene: docLstTSceneOf(docLstTVacant),
			want:  docLstTCell{code: 1, ensure: docLstTEnsureRequired},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w := docLstTArrange(t, tt.scene)
			res, ok := w.run(t)
			if !ok {
				return
			}
			w.checkCell(t, res, tt.want)
		})
	}
}

// TestDoctorLegacyURLAdviceWithoutListener checks that a legacy URL in the project settings keeps the ordinary remedy
// when nothing listens on the public port.
func TestDoctorLegacyURLAdviceWithoutListener(t *testing.T) {
	tests := map[string]struct {
		invalidWorkerPort bool
	}{
		"error: a project settings URL on a vacant port keeps the ordinary remedy":             {},
		"error: a project settings URL keeps the ordinary remedy when the status sample fails": {invalidWorkerPort: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w := docLstTArrange(t, docLstTSceneOf(docLstTVacant))
			if tt.invalidWorkerPort {
				w.f.env["CODEX_GATEWAY_WORKER_PORT"] = "65536"
			}
			settings := w.f.localSettingsPath()
			docCliTWriteFile(t, settings, docCliTSettingsJSON(docCliTLegacyURL), 0o600)
			res, ok := w.run(t)
			if !ok {
				return
			}
			wantURL := docCliTLegacyFileRemedy(settings, "effective", "project")
			e := docLstTExpect{code: 1}.also(docLstTExact("legacy URL", docLstTHeadURL, docLstTErr, 1, wantURL))
			if tt.invalidWorkerPort {
				e = e.with(docLstTErr, "model-gateway: model-gateway: CODEX_GATEWAY_WORKER_PORT is not a valid port")
			}
			docLstTAssert(t, res, e)
		})
	}
}

func TestDoctorWiringAdviceWithoutListener(t *testing.T) {
	tests := map[string]struct {
		conflict bool
	}{
		"error: a mode conflict keeps the ordinary remedy":     {conflict: true},
		"error: unconfigured wiring keeps the ordinary remedy": {},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w := docLstTArrange(t, docLstTSceneOf(docLstTVacant))
			var wantMode, wantURL, wantUnwired string
			if tt.conflict {
				settings := w.f.userSettingsPath()
				docCliTWriteFile(t, settings, docCliTSettingsJSON(docCliTLegacyURL), 0o600)
				wantMode = w.facts().modeRecord(docLstTFileWinsMode)
				wantURL = docCliTLegacyFileRemedy(settings, "shadowed", "user")
			} else {
				docCliTWriteFile(t, w.f.localSettingsPath(), "{}\n", 0o600)
				wantUnwired = docLstTHeadUnwired + ". Run /model-gateway:model-gateway, then use its env --write-project command and restart Claude Code."
			}

			res, ok := w.run(t)
			if !ok {
				return
			}
			docLstTAssert(t, res, docLstTExpect{code: 1}.also(
				docLstTOneIf(tt.conflict, "mode conflict", docLstTHeadMode, docLstTErr, wantMode),
				docLstTOneIf(tt.conflict, "legacy URL", docLstTHeadURL, docLstTErr, wantURL),
				docLstTOneIf(!tt.conflict, "unconfigured wiring", docLstTHeadUnwired, docLstTErr, wantUnwired),
			))

			if tt.conflict {
				lines := res.lines(docLstTErr)
				mode, legacyURL := slices.Index(lines, wantMode), slices.Index(lines, wantURL)
				if mode >= 0 && legacyURL >= 0 && mode >= legacyURL {
					t.Errorf("mode conflict must precede the legacy URL finding:\n%s", res.errs)
				}
			}
		})
	}
}
