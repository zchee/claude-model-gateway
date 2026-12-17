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

package serveworker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// parentEndSettle is how long the test lets the liveness watcher act on the parent's end before Run goes on to its
// token step. A watcher slower than this only lets Run reach the admission boundary, which also returns cleanly: the
// wait can hide the race on an overloaded machine, but it cannot fail a correct worker.
const parentEndSettle = 200 * time.Millisecond

// TestParentEndBeforeTokenStep pins the start of a supervised worker against the stop its own liveness watcher signals.
// The watcher cancels Run's context when the parent's end arrives, so a parent that ended just before the token step
// leaves Run's context cancelled there. That stop is the parent's, not the caller's, and gets the same clean return as
// a parent that ended at the admission boundary; only the caller's cancellation is reported.
func TestParentEndBeforeTokenStep(t *testing.T) {
	tests := map[string]struct {
		parentEnds   bool
		cancelCaller bool
		wantErr      error
	}{
		"success: a parent that ended before the token step gets a clean return and no report": {
			parentEnds: true,
		},
		"error: the caller's cancellation before the token step is reported": {
			cancelCaller: true,
			wantErr:      context.Canceled,
		},
		"error: the caller's cancellation is reported when the parent ended too": {
			parentEnds:   true,
			cancelCaller: true,
			wantErr:      context.Canceled,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			h := newInProcessHandoff(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reached := 0
			lookup := func(key string) (string, bool) {
				if key == "MODEL_GATEWAY_STATE_DIR" {
					reached++
					if reached == 1 {
						// The stop watchers are armed here and the token step comes next.
						if tc.parentEnds {
							if err := h.liveW.Close(); err != nil {
								t.Error(err)
							}
						}
						if tc.cancelCaller {
							cancel()
						}
						time.Sleep(parentEndSettle)
					}
				}
				v, ok := h.env[key]
				return v, ok
			}
			stdout, stderr := new(lossBuffer), new(lossBuffer)
			done := make(chan error, 1)
			go func() {
				done <- Run(ctx, Options{
					Lookup: lookup,
					Home:   func() (string, error) { return h.home, nil },
					Cwd:    func() (string, error) { return h.home, nil },
					Stdout: stdout,
					Stderr: stderr,
				})
			}()
			var runErr error
			select {
			case runErr = <-done:
			case <-time.After(lossBound):
				t.Fatalf("Run did not return within %v\nstderr:\n%s", lossBound, stderr)
			}
			if reached == 0 {
				t.Fatalf("the worker never resolved MODEL_GATEWAY_STATE_DIR, so the stop point was not reached; Run = %v", runErr)
			}
			switch {
			case tc.wantErr == nil && runErr != nil:
				t.Errorf("Run = %v; want a clean return for a parent that ended before the token step\nstderr:\n%s", runErr, stderr)
			case tc.wantErr != nil && !errors.Is(runErr, tc.wantErr):
				t.Errorf("Run = %v; want %v", runErr, tc.wantErr)
			}
			if got := lossReportBytes(t, h.reportR); len(got) != 0 {
				t.Errorf("report bytes = %q; want none from a worker that stopped before its token step", got)
			}
			if strings.Contains(stdout.String(), "listening") {
				t.Errorf("the worker announced a listener: %q", stdout)
			}
		})
	}
}
