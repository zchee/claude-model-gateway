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

//go:build unix

package selfinstall

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/zchee/claude-model-gateway/internal/configanchor"
	"github.com/zchee/claude-model-gateway/internal/paths"
)

// cpeTRefusal is the refusal WithEligibleHome reports for a home whose history or legacy installation forbids
// publication.
const cpeTRefusal = "model-gateway: legacy installation detected; keep using the Node plugin."

// Registry documents. The legacy entry is the installed-plugin record the registry reader's own tests use.
const (
	cpeTRegistryLegacy        = `{"plugins":{"model-gateway@eigenwise-toolshed":[{"version":"0.52.0","scope":"user","installPath":"/installs/0.52.0"}]}}`
	cpeTRegistryNoPlugins     = `{"other":{}}`
	cpeTRegistryTwoPlugins    = `{"plugins":{"model-gateway@eigenwise-toolshed":[{"version":"0.52.0","scope":"user","installPath":"/installs/0.52.0"}]},"plugins":{}}`
	cpeTRegistryTwoKeys       = `{"plugins":{"model-gateway@eigenwise-toolshed":[{"version":"0.52.0","scope":"user","installPath":"/installs/0.52.0"}],"model-gateway@eigenwise-toolshed":[]}}`
	cpeTRegistryNoInstallPath = `{"plugins":{"model-gateway@eigenwise-toolshed":[{"version":"0.52.0","scope":"user"}]}}`
	cpeTRegistryNumberPath    = `{"plugins":{"model-gateway@eigenwise-toolshed":[{"version":"0.52.0","scope":"user","installPath":52}]}}`
	cpeTRegistryNULPath       = `{"plugins":{"model-gateway@eigenwise-toolshed":[{"version":"0.52.0","scope":"user","installPath":"/installs/\u00000.52.0"}]}}`
	cpeTRegistryOtherKey      = `{"plugins":{"model-gateway@fork":[{"version":"0.40.0","scope":"user","installPath":"/installs/0.40.0"}]}}`
	cpeTRegistryEmptyKey      = `{"plugins":{"model-gateway@eigenwise-toolshed":[]}}`
	cpeTRegistryTruncated     = `{"plugins":{"model-gateway@eigenwise-toolshed":[`
	cpeTRegistryNotObject     = `["model-gateway@eigenwise-toolshed"]`
	cpeTRegistryPluginsArray  = `{"plugins":[{"model-gateway@eigenwise-toolshed":[{"installPath":"/installs/0.52.0"}]}]}`
	cpeTRegistryKeyObject     = `{"plugins":{"model-gateway@eigenwise-toolshed":{"version":"0.52.0","scope":"user","installPath":"/installs/0.52.0"}}}`
	cpeTRegistryRelative      = `{"plugins":{"model-gateway@eigenwise-toolshed":[{"version":"0.52.0","scope":"user","installPath":"installs/0.52.0"}]}}`
)

// cpeTRegistry is what sits at one registry path. The zero value is absence.
type cpeTRegistry struct {
	// data is the content of the regular file.
	data string
	// empty puts a regular file of zero bytes at the path.
	empty bool
	// directory puts an empty directory at the path instead.
	directory bool
}

// cpeTImage is what sits at one launcher name.
type cpeTImage int

const (
	cpeTAbsent cpeTImage = iota
	// cpeTGoCommand and cpeTGoUpdater are the Go renderer's launcher and updater.
	cpeTGoCommand
	cpeTGoUpdater
	// Former Go launchers are not valid images for the split installation.
	cpeTFormerGoCommand
	cpeTFormerGoUpdater
	// cpeTNodeCommand and cpeTNodeUpdater are the pinned images the Node plugin published.
	cpeTNodeCommand
	cpeTNodeUpdater
	// cpeTNodeCommandPart is the first half of the Node command launcher: historical bytes cut short.
	cpeTNodeCommandPart
	// cpeTGoCommandPart is the first half of the Go command launcher: a publication cut short.
	cpeTGoCommandPart
	// cpeTGoCommandAltered is the Go command launcher with one line appended.
	cpeTGoCommandAltered
	// cpeTUnknown is a launcher that neither publisher ever wrote.
	cpeTUnknown
	// The role-specific links target valid renderer bytes of their respective roles.
	cpeTLinkToGoCommand
	cpeTLinkToGoUpdater
	// cpeTDirectory is an empty directory.
	cpeTDirectory
)

// cpeTHome is one private home holding every path the eligibility rules consult. Its root is resolved, so that no
// component of any of these paths is a symbolic link. The state override always points away from the normal gateway
// home, so that a predicate evaluated at the override instead is caught.
type cpeTHome struct {
	root, home, gatewayHome, stateOverride string
	launcher, updater, breadcrumb          string
	cacheRegistry, configRegistry          string
	env                                    map[string]string
}

func cpeTNewHome(t *testing.T) *cpeTHome {
	t.Helper()
	return cpeTNewHomeAt(t, t.TempDir())
}

func cpeTNewHomeAt(t *testing.T, dir string) *cpeTHome {
	t.Helper()
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &cpeTHome{root: root, home: filepath.Join(root, "home"), stateOverride: filepath.Join(root, "state-override")}
	h.gatewayHome = filepath.Join(h.home, ".claude", "model-gateway")
	h.launcher = filepath.Join(h.gatewayHome, "model-gateway.js")
	h.updater = filepath.Join(h.gatewayHome, "update.js")
	h.breadcrumb = filepath.Join(h.home, ".claude", "toolshed", "registry", "model-gateway.json")
	h.cacheRegistry = filepath.Join(root, "plugin-cache", "installed_plugins.json")
	h.configRegistry = filepath.Join(h.home, ".claude", "plugins", "installed_plugins.json")
	h.env = map[string]string{
		"HOME":                         h.home,
		"CLAUDE_CODE_PLUGIN_CACHE_DIR": filepath.Dir(h.cacheRegistry),
		"MODEL_GATEWAY_STATE_DIR":      h.stateOverride,
	}
	sinsTMkdir(t, h.home, 0o700)

	// The fixture is only meaningful while the resolver agrees with it: the normal gateway home, an effective state
	// override elsewhere, and the two registries in search order.
	type resolved struct {
		GatewayHome, StateDir string
		Registries            []string
	}
	var got resolved
	r := h.resolver()
	if got.GatewayHome, err = r.LegacyGatewayHome(); err != nil {
		t.Fatal(err)
	}
	if got.StateDir, err = r.StateDir(); err != nil {
		t.Fatal(err)
	}
	if got.Registries, err = r.PluginRegistryPaths(); err != nil {
		t.Fatal(err)
	}
	want := resolved{GatewayHome: h.gatewayHome, StateDir: h.stateOverride, Registries: []string{h.cacheRegistry, h.configRegistry}}
	if diff := gocmp.Diff(want, got); diff != "" {
		t.Fatalf("fixture precondition: resolver paths (-want +got):\n%s", diff)
	}
	return h
}

func (h *cpeTHome) resolver() paths.Resolver { return sinsTResolver(h.env) }

// publication is the command-only publication of this home.
// imageBytes returns fixture bytes for the specified launcher image.
func (h *cpeTHome) imageBytes(t *testing.T, kind cpeTImage) []byte {
	t.Helper()
	switch kind {
	case cpeTGoCommand:
		return legacyImgTRead(t, "go-0.57.0-command-launcher.js")
	case cpeTGoUpdater:
		return legacyImgTRead(t, "go-0.57.0-update-launcher.js")
	case cpeTFormerGoCommand, cpeTFormerGoUpdater:
		name := "go-0.57.0-command-launcher.js"
		if kind == cpeTFormerGoUpdater {
			name = "go-0.57.0-update-launcher.js"
		}
		body := legacyImgTRead(t, name)
		return []byte(strings.Replace(string(body), "join(__dirname, '..', 'claude-model-gateway', 'bin', 'model-gateway')", "join(__dirname, 'bin', 'model-gateway')", 1))
	case cpeTNodeCommand:
		return legacyImgTRead(t, legacyImgTCommandFile)
	case cpeTNodeUpdater:
		return legacyImgTRead(t, legacyImgTUpdaterFile)
	case cpeTNodeCommandPart:
		data := legacyImgTRead(t, legacyImgTCommandFile)
		return data[:len(data)/2]
	case cpeTGoCommandPart:
		data := legacyImgTRead(t, "go-0.57.0-command-launcher.js")
		return data[:len(data)/2]
	case cpeTGoCommandAltered:
		return append(legacyImgTRead(t, "go-0.57.0-command-launcher.js"), "// altered\n"...)
	case cpeTUnknown:
		return []byte("#!/usr/bin/env node\n'use strict';\nconsole.log('written by neither publisher');\n")
	default:
		t.Fatalf("fixture: image %d has no bytes", kind)
		return nil
	}
}

// place puts kind at path with mode 0600, creating missing parents 0700.
func (h *cpeTHome) place(t *testing.T, path string, kind cpeTImage) {
	t.Helper()
	switch kind {
	case cpeTAbsent:
	case cpeTDirectory:
		sinsTMkdir(t, path, 0o700)
	case cpeTLinkToGoCommand, cpeTLinkToGoUpdater:
		elsewhere := filepath.Join(h.root, "elsewhere", filepath.Base(path))
		image := cpeTGoCommand
		if kind == cpeTLinkToGoUpdater {
			image = cpeTGoUpdater
		}
		sinsTWrite(t, elsewhere, h.imageBytes(t, image), 0o600)
		sinsTMkdir(t, filepath.Dir(path), 0o700)
		if err := os.Symlink(elsewhere, path); err != nil {
			t.Fatal(err)
		}
	default:
		sinsTWrite(t, path, h.imageBytes(t, kind), 0o600)
	}
}

// placeRegistry puts reg at path.
func (h *cpeTHome) placeRegistry(t *testing.T, path string, reg cpeTRegistry) {
	t.Helper()
	switch {
	case reg.directory:
		sinsTMkdir(t, path, 0o700)
	case reg.empty:
		sinsTWrite(t, path, nil, 0o600)
	case reg.data != "":
		sinsTWrite(t, path, []byte(reg.data), 0o600)
	}
}

// Inputs an error can name.
const (
	cpeTInputCache    = "cache registry"
	cpeTInputConfig   = "config registry"
	cpeTInputLauncher = "launcher"
	cpeTInputUpdater  = "updater"
)

// input returns the absolute path an error about role must name.
func (h *cpeTHome) input(t *testing.T, role string) string {
	t.Helper()
	switch role {
	case cpeTInputCache:
		return h.cacheRegistry
	case cpeTInputConfig:
		return h.configRegistry
	case cpeTInputLauncher:
		return h.launcher
	case cpeTInputUpdater:
		return h.updater
	default:
		t.Fatalf("fixture: unknown input %q", role)
		return ""
	}
}

// checkInput fails unless err reports the input of role exactly, as cpeTCheckPath requires, with every other input
// of this home as a competitor.
func (h *cpeTHome) checkInput(t *testing.T, call string, err error, role string) {
	t.Helper()
	cpeTCheckPath(t, call, err, h.input(t, role), h.competitors()...)
}

// competitors returns every path of this home a diagnostic could name instead of the reporting one: the home, the
// normal gateway home, both registries, both launchers and the state override. cpeTCheckPath skips the reporting path
// itself and its ancestors.
func (h *cpeTHome) competitors() []string {
	return []string{h.home, h.gatewayHome, h.cacheRegistry, h.configRegistry, h.launcher, h.updater, h.stateOverride}
}

// cpeTCheckPath fails unless the outermost *fs.PathError in the chain of a non-nil err, the one errors.As finds first,
// has want as its Path exactly, and unless the text of err names none of competitors. A competitor contained in want,
// want itself or one of its ancestors, is not checked there: an echo of want in an inner cause names it.
func cpeTCheckPath(t *testing.T, call string, err error, want string, competitors ...string) {
	t.Helper()
	if err == nil {
		return
	}
	if pathErr, ok := errors.AsType[*fs.PathError](err); !ok {
		t.Errorf("%s error %q carries no *fs.PathError; want one whose Path is %s", call, err, want)
	} else if pathErr.Path != want {
		t.Errorf("%s error reports the path %s; want exactly %s", call, pathErr.Path, want)
	}
	text := err.Error()
	for _, other := range competitors {
		if !strings.Contains(want, other) && strings.Contains(text, other) {
			t.Errorf("%s error %q names %s; want only %s", call, text, other, want)
		}
	}
}

// cpeTEntry is what an observer sees of one directory entry without following a symbolic link. Access and change
// times are left out: reading changes the one, and a legitimate rename can change the other. So a chmod to the mode
// an entry already has, or a write that is later undone, does not show in an entry.
type cpeTEntry struct {
	Mode       fs.FileMode
	Dev, Inode uint64
	ModTime    time.Time
	Digest     string
	Target     string
}

// cpeTStat describes one entry without following a final symbolic link.
func cpeTStat(t *testing.T, path string) cpeTEntry {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("lstat %s: no stat_t", path)
	}
	entry := cpeTEntry{Mode: info.Mode(), Dev: uint64(st.Dev), Inode: st.Ino, ModTime: info.ModTime()}
	switch {
	case info.Mode().IsRegular():
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		entry.Digest = sinsTDigest(data)
	case info.Mode()&fs.ModeSymlink != 0:
		if entry.Target, err = os.Readlink(path); err != nil {
			t.Fatalf("readlink %s: %v", path, err)
		}
	}
	return entry
}

// cpeTTree records every entry below root, root included as ".". An entry added or removed anywhere, a lock or
// temporary file included, changes the record, as does one whose mode, inode, bytes, link target or modification time
// differs. A change that is undone before the record is taken does not.
func cpeTTree(t *testing.T, root string) map[string]cpeTEntry {
	t.Helper()
	tree := map[string]cpeTEntry{}
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		tree[rel] = cpeTStat(t, path)
		return nil
	})
	if err != nil {
		t.Fatalf("record %s: %v", root, err)
	}
	return tree
}

func cpeTEligibleCall(t *testing.T, resolver paths.Resolver) (allowed bool, err error) {
	defer sinsTRecover(t, "Eligible", &err)
	return Eligible(resolver)
}

func cpeTWithEligibleHomeCall(t *testing.T, ctx context.Context, resolver paths.Resolver, operation func(context.Context) error) (err error) {
	defer sinsTRecover(t, "WithEligibleHome", &err)
	return WithEligibleHome(ctx, resolver, operation)
}

// cpeTInitializeGoState uses the same admitted check and anchored initialization as env writes.
func cpeTInitializeGoState(ctx context.Context, resolver paths.Resolver) error {
	gateway, err := resolver.GoGatewayHome()
	if err != nil {
		return err
	}
	anchor := configanchor.From(ctx, gateway)
	if anchor == nil {
		return &fs.PathError{Op: "initialize", Path: gateway, Err: configanchor.ErrChanged}
	}
	if err := CheckAdmittedEvidence(ctx); err != nil {
		return err
	}
	return anchor.InitializeGoGateway()
}

// cpeTUnchanged fails when the tree below root differs from before.
func cpeTUnchanged(t *testing.T, call, root string, before map[string]cpeTEntry) {
	t.Helper()
	if diff := gocmp.Diff(before, cpeTTree(t, root)); diff != "" {
		t.Errorf("%s changed the fixture (-before +after):\n%s", call, diff)
	}
}

func TestCommandPublisherEligibility(t *testing.T) {
	tests := map[string]struct {
		// cache and config are the two registries in search order.
		cache, config cpeTRegistry
		// launcher and updater are the files at model-gateway.js and update.js in the gateway home.
		launcher, updater cpeTImage
		// want is the permission when wantErr is empty.
		want bool
		// wantErr names the input the error must report.
		wantErr string
	}{
		"error: an unreadable registry is reported": {
			config: cpeTRegistry{directory: true}, wantErr: cpeTInputConfig,
		},
		"error: a legacy entry and both Node launchers refuse": {
			cache: cpeTRegistry{data: cpeTRegistryLegacy}, launcher: cpeTNodeCommand, updater: cpeTNodeUpdater,
		},
		"error: a malformed registry is reported": {
			cache: cpeTRegistry{data: cpeTRegistryTruncated}, wantErr: cpeTInputCache,
		},
		"error: an altered command launcher is reported": {
			launcher: cpeTGoCommandAltered, wantErr: cpeTInputLauncher,
		},

		// Every registry is read strictly.

		// Catches a predicate that refuses a home with no evidence at all, both launcher names missing.
		"success: no registry and no launcher is a fresh home": {
			want: true,
		},
		// Catches a prefix match on the plugin name, or a valid object without the key read as malformed.
		"success: an absent exact key in both registries is not an installation": {
			cache: cpeTRegistry{data: cpeTRegistryOtherKey}, config: cpeTRegistry{data: cpeTRegistryOtherKey}, want: true,
		},
		// Catches a present but empty exact-key list read as an installation.
		"success: an empty exact-key list is not an installation": {
			cache: cpeTRegistry{data: cpeTRegistryEmptyKey}, config: cpeTRegistry{data: cpeTRegistryEmptyKey}, want: true,
		},
		// Catches a predicate that ignores the cache registry.
		"success: a legacy entry in the cache registry refuses": {
			cache: cpeTRegistry{data: cpeTRegistryLegacy},
		},
		// Catches a predicate that stops at the first registry that exists.
		"success: a legacy entry in the config registry refuses behind a cache registry without the key": {
			cache: cpeTRegistry{data: cpeTRegistryOtherKey}, config: cpeTRegistry{data: cpeTRegistryLegacy},
		},
		// Catches a decode error read as absence and the home called fresh.
		"error: a truncated cache registry is reported": {
			cache: cpeTRegistry{data: cpeTRegistryTruncated}, wantErr: cpeTInputCache,
		},
		// Catches a predicate that stops after the absent cache registry, or reports the wrong registry.
		"error: a truncated config registry is reported after an absent cache registry": {
			config: cpeTRegistry{data: cpeTRegistryTruncated}, wantErr: cpeTInputConfig,
		},
		// Catches a predicate that stops reading at the first legacy entry and misses a damaged registry.
		"error: a truncated config registry is reported beside a legacy entry in the cache registry": {
			cache: cpeTRegistry{data: cpeTRegistryLegacy}, config: cpeTRegistry{data: cpeTRegistryTruncated}, wantErr: cpeTInputConfig,
		},
		// Catches a registry whose root is not an object read as having no plugins.
		"error: a registry that is not an object is reported": {
			config: cpeTRegistry{data: cpeTRegistryNotObject}, wantErr: cpeTInputConfig,
		},
		// Catches a plugins member of the wrong type read as having no plugins.
		"error: a registry whose plugins member is not an object is reported": {
			cache: cpeTRegistry{data: cpeTRegistryPluginsArray}, wantErr: cpeTInputCache,
		},
		// Catches an object without a plugins member read as a registry with no plugins.
		"error: a registry without a plugins member is reported": {
			config: cpeTRegistry{data: cpeTRegistryNoPlugins}, wantErr: cpeTInputConfig,
		},
		// Catches a present file of zero bytes read as absence.
		"error: an empty registry file is reported": {
			cache: cpeTRegistry{empty: true}, wantErr: cpeTInputCache,
		},
		// Catches two plugins members resolved by whichever a decoder keeps, the one with the entry or the empty one.
		"error: a registry with two plugins members is reported": {
			config: cpeTRegistry{data: cpeTRegistryTwoPlugins}, wantErr: cpeTInputConfig,
		},
		// Catches two exact-key members resolved by whichever a decoder keeps, the one with the entry or the empty one.
		"error: a registry with two exact-key members is reported": {
			cache: cpeTRegistry{data: cpeTRegistryTwoKeys}, wantErr: cpeTInputCache,
		},
		// Catches an entry without an install path counted as an installation or dropped.
		"error: a legacy entry without an install path is reported": {
			config: cpeTRegistry{data: cpeTRegistryNoInstallPath}, wantErr: cpeTInputConfig,
		},
		// Catches an install path that is not a string counted as an installation or dropped.
		"error: a legacy entry whose install path is not a string is reported": {
			cache: cpeTRegistry{data: cpeTRegistryNumberPath}, wantErr: cpeTInputCache,
		},
		// Catches an install path checked only for being a string that starts with a separator: a decoded NUL byte
		// cannot occur in a file name.
		"error: a legacy entry whose install path holds a NUL byte is reported": {
			config: cpeTRegistry{data: cpeTRegistryNULPath}, wantErr: cpeTInputConfig,
		},
		// Catches an exact key whose value is not an array read as no installation.
		"error: a registry whose exact key is not an array is reported": {
			config: cpeTRegistry{data: cpeTRegistryKeyObject}, wantErr: cpeTInputConfig,
		},
		// Catches an entry with a relative install path accepted, or dropped as install.ReadEntries drops errors.
		"error: a legacy entry with a relative install path is reported": {
			cache: cpeTRegistry{data: cpeTRegistryRelative}, wantErr: cpeTInputCache,
		},
		// Catches a read error at a registry path read as absence.
		"error: a directory at the config registry path is not absence": {
			config: cpeTRegistry{directory: true}, wantErr: cpeTInputConfig,
		},

		// Without history, each present launcher is compared with the images of its own role.

		// Catches a missing updater beside the Go command read as a partial image.
		"success: a Go command launcher without an updater is not legacy": {
			launcher: cpeTGoCommand, want: true,
		},
		// Catches the Go images mistaken for legacy evidence.
		"success: the Go command launcher and updater are not legacy": {
			launcher: cpeTGoCommand, updater: cpeTGoUpdater, want: true,
		},
		// Catches a predicate that consults only the registries.
		"success: the pinned Node command launcher is legacy evidence": {
			launcher: cpeTNodeCommand,
		},
		// Catches a predicate that inspects only the command launcher.
		"success: the pinned Node updater alone is legacy evidence": {
			updater: cpeTNodeUpdater,
		},
		// Catches a legacy updater outweighed by a Go command beside it.
		"success: the pinned Node updater beside a Go command launcher is legacy evidence": {
			launcher: cpeTGoCommand, updater: cpeTNodeUpdater,
		},
		// Catches a prefix comparison that accepts historical bytes cut short.
		"error: partial Node command bytes are reported": {
			launcher: cpeTNodeCommandPart, wantErr: cpeTInputLauncher,
		},
		// Catches a comparison that tolerates trailing bytes after the Go image.
		"error: an altered Go command launcher is reported": {
			launcher: cpeTGoCommandAltered, wantErr: cpeTInputLauncher,
		},
		// Catches images compared without their role: the Node updater at the command name.
		"error: the Node updater at the command name is the wrong role": {
			launcher: cpeTNodeUpdater, wantErr: cpeTInputLauncher,
		},
		// Catches the Go updater accepted at the command name.
		"error: the Go updater at the command name is the wrong role": {
			launcher: cpeTGoUpdater, wantErr: cpeTInputLauncher,
		},
		// Catches the Go command accepted at the updater name.
		"error: the Go command at the updater name is the wrong role": {
			launcher: cpeTGoCommand, updater: cpeTGoCommand, wantErr: cpeTInputUpdater,
		},
		// Catches the Node command accepted at the updater name.
		"error: the Node command at the updater name is the wrong role": {
			updater: cpeTNodeCommand, wantErr: cpeTInputUpdater,
		},
		// Catches an unrecognized updater excused because the command launcher beside it matches.
		"error: an unknown updater beside an exact Go command launcher is reported": {
			launcher: cpeTGoCommand, updater: cpeTUnknown, wantErr: cpeTInputUpdater,
		},
		// Catches an unrecognized updater excused because the legacy command launcher already decided.
		"error: an unknown updater beside the Node command launcher is reported": {
			launcher: cpeTNodeCommand, updater: cpeTUnknown, wantErr: cpeTInputUpdater,
		},
		// Catches a launcher read that follows a symbolic link to the Go image.
		"error: a symlinked command launcher is not followed": {
			launcher: cpeTLinkToGoCommand, wantErr: cpeTInputLauncher,
		},
		// Catches a read error at a launcher name read as absence.
		"error: a directory at the updater name is not absence": {
			updater: cpeTDirectory, wantErr: cpeTInputUpdater,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h := cpeTNewHome(t)
			h.placeRegistry(t, h.cacheRegistry, tt.cache)
			h.placeRegistry(t, h.configRegistry, tt.config)
			h.place(t, h.launcher, tt.launcher)
			h.place(t, h.updater, tt.updater)
			cpeTAge(t, h.root)
			resolver := h.resolver()
			before := cpeTTree(t, h.root)

			allowed, err := cpeTEligibleCall(t, resolver)
			if tt.wantErr != "" {
				if allowed || err == nil {
					t.Errorf("Eligible() = %v, %v; want false and an error naming the %s %s", allowed, err, tt.wantErr, h.input(t, tt.wantErr))
				}
				h.checkInput(t, "Eligible()", err, tt.wantErr)
			} else if allowed != tt.want || err != nil {
				t.Errorf("Eligible() = %v, %v; want %v, nil", allowed, err, tt.want)
			}
			cpeTUnchanged(t, "Eligible()", h.root, before)

			ran := false
			err = cpeTWithEligibleHomeCall(t, t.Context(), resolver, func(context.Context) error {
				ran = true
				return nil
			})
			switch {
			case tt.wantErr != "":
				if ran || err == nil {
					t.Errorf("WithEligibleHome() ran the operation: %v, returned %v; want no operation and an error naming the %s", ran, err, tt.wantErr)
				}
				h.checkInput(t, "WithEligibleHome()", err, tt.wantErr)
			case !tt.want:
				if ran {
					t.Errorf("WithEligibleHome() ran the operation in an ineligible home")
				}
				cpeTCheckRefusal(t, "WithEligibleHome()", err)
			default:
				if !ran || err != nil {
					t.Errorf("WithEligibleHome() ran the operation: %v, returned %v; want it run and nil", ran, err)
				}
			}
			cpeTUnchanged(t, "WithEligibleHome()", h.root, before)
		})
	}
}

// cpeTCheckRefusal fails unless err is the refusal of an ineligible home.
func cpeTCheckRefusal(t *testing.T, call string, err error) {
	t.Helper()
	if !errors.Is(err, ErrLegacy) {
		t.Fatalf("%s = %v; want ErrLegacy", call, err)
	}
	if diff := gocmp.Diff(cpeTRefusal, err.Error()); diff != "" {
		t.Errorf("%s error mismatch (-want +got):\n%s", call, diff)
	}
}
