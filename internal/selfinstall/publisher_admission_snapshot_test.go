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

//go:build darwin || linux

package selfinstall

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestGoStateInitializationUsesAdmittedRegistries(t *testing.T) {
	const clean = `{"plugins":{}}` + " "
	const otherClean = `{"plugins":{}}` + "\t"
	alternateCache := func(h *cpeTHome) string {
		return filepath.Join(h.root, "other-cache", filepath.Base(h.cacheRegistry))
	}
	tests := map[string]struct {
		configAbsent bool
		prepare      func(*testing.T, *cpeTHome)
		change       func(*testing.T, *cpeTHome)
	}{
		"success: unchanged registries": {},
		"error: identical config registry at a new inode": {
			change: func(t *testing.T, h *cpeTHome) {
				before := cpeTStat(t, h.configRegistry)
				replaceRegistryFixture(t, h.configRegistry, clean)
				after := cpeTStat(t, h.configRegistry)
				if before.Dev != after.Dev || before.Inode == after.Inode || before.Mode != after.Mode ||
					before.Digest != after.Digest || !before.ModTime.Equal(cpeTAged) || !after.ModTime.Equal(cpeTAged) {
					t.Fatal("fixture must change only registry identity while preserving bytes, mode and fixed mtime")
				}
			},
		},
		"error: config registry replaced by a Node registration": {
			change: func(t *testing.T, h *cpeTHome) {
				replaceRegistryFixture(t, h.configRegistry, cpeTRegistryLegacy)
			},
		},
		"error: a previously absent config registry appears": {
			configAbsent: true,
			change: func(t *testing.T, h *cpeTHome) {
				h.placeRegistry(t, h.configRegistry, cpeTRegistry{data: clean})
			},
		},
		"error: the lookup switches between hard links to one clean registry": {
			prepare: func(t *testing.T, h *cpeTHome) {
				other := alternateCache(h)
				sinsTMkdir(t, filepath.Dir(other), 0o700)
				if err := os.Link(h.cacheRegistry, other); err != nil {
					t.Fatal(err)
				}
			},
			change: func(t *testing.T, h *cpeTHome) {
				other := alternateCache(h)
				if got, want := cpeTStat(t, other), cpeTStat(t, h.cacheRegistry); got != want {
					t.Fatalf("alternate registry must name the same unchanged inode: %+v vs %+v", got, want)
				}
				h.env["CLAUDE_CODE_PLUGIN_CACHE_DIR"] = filepath.Dir(other)
			},
		},
		"error: registry bytes change in place at the same size, inode, mode and mtime": {
			change: func(t *testing.T, h *cpeTHome) {
				before := cpeTStat(t, h.configRegistry)
				beforeBytes, err := os.ReadFile(h.configRegistry)
				if err != nil {
					t.Fatal(err)
				}
				if len(beforeBytes) != len(otherClean) {
					t.Fatalf("fixture registry byte lengths differ: %d vs %d", len(beforeBytes), len(otherClean))
				}
				sinsTWrite(t, h.configRegistry, []byte(otherClean), 0o600)
				if err := os.Chtimes(h.configRegistry, cpeTAged, cpeTAged); err != nil {
					t.Fatal(err)
				}
				after := cpeTStat(t, h.configRegistry)
				if before.Dev != after.Dev || before.Inode != after.Inode || before.Mode != after.Mode ||
					before.Digest == after.Digest || !before.ModTime.Equal(after.ModTime) {
					t.Fatal("fixture must change registry bytes without replacing its inode or metadata")
				}
			},
		},
		"error: registry mode changes without replacing the file": {
			change: func(t *testing.T, h *cpeTHome) {
				if err := os.Chmod(h.configRegistry, 0o400); err != nil {
					t.Fatal(err)
				}
			},
		},
		"error: admitted registry disappears": {
			change: func(t *testing.T, h *cpeTHome) {
				if err := os.Remove(h.configRegistry); err != nil {
					t.Fatal(err)
				}
			},
		},
		"error: the admitted cache gains Node while the lookup points to a clean cache": {
			change: func(t *testing.T, h *cpeTHome) {
				otherCache := filepath.Join(h.root, "other-cache", filepath.Base(h.cacheRegistry))
				h.placeRegistry(t, otherCache, cpeTRegistry{data: clean})
				replaceRegistryFixture(t, h.cacheRegistry, cpeTRegistryLegacy)
				h.env["CLAUDE_CODE_PLUGIN_CACHE_DIR"] = filepath.Dir(otherCache)
			},
		},
	}
	for name, tt := range tests {
		for layout, linked := range map[string]bool{"direct configuration": false, "linked configuration": true} {
			t.Run(name+"/"+layout, func(t *testing.T) {
				h := racePublicationHome(t, linked)
				h.placeRegistry(t, h.cacheRegistry, cpeTRegistry{data: clean})
				// Keep the configuration binding present even when its registry is absent.
				sinsTMkdir(t, filepath.Dir(h.configRegistry), 0o700)
				if !tt.configAbsent {
					h.placeRegistry(t, h.configRegistry, cpeTRegistry{data: clean})
				}
				if tt.change != nil && !tt.configAbsent {
					sinsTWrite(t, h.breadcrumb, []byte("{\"schemaVersion\":1,\"name\":\"model-gateway\"}\n"), 0o600)
				}
				if tt.prepare != nil {
					tt.prepare(t, h)
				}
				cpeTAge(t, h.root)
				_ = publishFromAdmission(t, h, "Go state initialization", tt.change)
				if tt.change == nil {
					for _, path := range []string{h.gatewayHome, filepath.Dir(filepath.Dir(h.breadcrumb))} {
						if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
							t.Errorf("compatibility directory %s = %v; want absent", path, err)
						}
					}
				}
			})
		}
	}
}

func replaceRegistryFixture(t *testing.T, path, data string) {
	t.Helper()
	staged := path + ".replacement"
	sinsTWrite(t, staged, []byte(data), 0o600)
	if err := os.Chtimes(staged, cpeTAged, cpeTAged); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staged, path); err != nil {
		t.Fatal(err)
	}
}

func publishFromAdmission(t *testing.T, h *cpeTHome, effect string, change func(*testing.T, *cpeTHome)) error {
	t.Helper()
	r := h.resolver()
	var before map[string]cpeTEntry
	err := WithEligibleHome(t.Context(), r, func(ctx context.Context) error {
		if change != nil {
			change(t, h)
		}
		before = cpeTTree(t, h.root)
		return cpeTInitializeGoState(ctx, r)
	})
	if before == nil {
		t.Fatalf("%s was not reached after locked admission: %v", effect, err)
	}
	if change != nil {
		if err == nil {
			t.Errorf("%s succeeded; want refusal before initializing Go state", effect)
		}
		cpeTUnchanged(t, effect, h.root, before)
		return err
	}
	if err != nil {
		t.Fatalf("%s with unchanged inputs: %v", effect, err)
	}
	goHome, err := r.GoGatewayHome()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(goHome); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Errorf("Go state directory = %v, %v; want real mode 0700 directory", info, err)
	}
	for _, path := range []string{h.launcher, h.updater, h.breadcrumb} {
		key, err := filepath.Rel(h.root, path)
		if err != nil {
			t.Fatal(err)
		}
		if want, existed := before[key]; existed {
			if got := cpeTStat(t, path); got != want {
				t.Errorf("%s changed %s: got %+v, want %+v", effect, path, got, want)
			}
		} else if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s = %v after %s; want absent", path, err, effect)
		}
	}
	return nil
}
