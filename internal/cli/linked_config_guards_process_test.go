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

package cli_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"
)

const configLinkPriorStable = "#!/bin/sh\n[ \"$1\" = version ] || exit 2\nprintf '%s\\n' '0.9.0'\n"

func (f configLinkHome) legacyInstall(t *testing.T, disabled bool) string {
	t.Helper()
	root := filepath.Join(f.base, "old-plugin")
	oldCLI := filepath.Join(root, "bin", "model-gateway.js")
	configLinkWrite(t, oldCLI, "#!/usr/bin/env node\nprocess.exitCode = 2;\n", 0o600)
	configLinkWrite(t, filepath.Join(f.physical, "plugins", "installed_plugins.json"), fmt.Sprintf("{\"plugins\":{\"model-gateway@eigenwise-toolshed\":[{\"version\":\"0.52.0\",\"scope\":\"user\",\"installPath\":%q}]}}\n", root), 0o600)
	configLinkWrite(t, f.userSettings(), fmt.Sprintf("{\"enabledPlugins\":{\"model-gateway@eigenwise-toolshed\":%t}}\n", !disabled), 0o600)
	return oldCLI
}

type configLinkTreeEntry struct {
	mode          fs.FileMode
	device, inode uint64
	mtime         time.Time
	data          string
}

func configLinkSnapshot(t testing.TB, root string) map[string]configLinkTreeEntry {
	t.Helper()
	tree := make(map[string]configLinkTreeEntry)
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("missing native identity for %s", path)
		}
		item := configLinkTreeEntry{mode: info.Mode(), device: uint64(st.Dev), inode: st.Ino, mtime: info.ModTime()}
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			item.data, err = os.Readlink(path)
		case entry.Type().IsRegular():
			var body []byte
			body, err = os.ReadFile(path)
			item.data = string(body)
		}
		if err != nil {
			return err
		}
		tree[path] = item
		return nil
	}); err != nil && (len(tree) != 0 || !errors.Is(err, fs.ErrNotExist)) {
		t.Fatalf("physical snapshot %s: %v", root, err)
	}
	return tree
}

func configLinkUnchanged(t testing.TB, root string, before map[string]configLinkTreeEntry) {
	t.Helper()
	if diff := gocmp.Diff(before, configLinkSnapshot(t, root), gocmp.AllowUnexported(configLinkTreeEntry{})); diff != "" {
		t.Errorf("physical tree %s changed (-before +after):\n%s", root, diff)
	}
}

func TestConfigLinkUntrustedConfiguration(t *testing.T) {
	tests := map[string]struct {
		arrange func(*testing.T, configLinkHome)
		cause   string
	}{
		"error: missing link target is reported": {arrange: func(t *testing.T, f configLinkHome) { configLinkReplace(t, f, "../absent") }, cause: "configuration link target is missing"},
		"error: ordinary file target is not a directory": {arrange: func(t *testing.T, f configLinkHome) {
			target := filepath.Join(f.base, "file")
			configLinkWrite(t, target, "not a directory\n", 0o600)
			configLinkReplace(t, f, target)
		}, cause: "configuration link target is not a directory"},
		"error: group-writable target is untrusted":           {arrange: func(t *testing.T, f configLinkHome) { configLinkChmod(t, f.physical, 0o770) }, cause: "configuration path is not trusted"},
		"error: other-writable target is untrusted":           {arrange: func(t *testing.T, f configLinkHome) { configLinkChmod(t, f.physical, 0o707) }, cause: "configuration path is not trusted"},
		"error: writable target ancestor is untrusted":        {arrange: func(t *testing.T, f configLinkHome) { configLinkUnsafeAncestor(t, f, 0o770) }, cause: "configuration path is not trusted"},
		"error: sticky writable target ancestor is untrusted": {arrange: func(t *testing.T, f configLinkHome) { configLinkUnsafeAncestor(t, f, 0o777|fs.ModeSticky) }, cause: "configuration path is not trusted"},
		"error: target traversal cannot clean away an extra link": {arrange: func(t *testing.T, f configLinkHome) {
			configLinkMkdir(t, filepath.Join(f.base, "other", "inside"))
			configLinkMkdir(t, filepath.Join(f.base, "other", "storage"))
			configLinkSymlink(t, "other/inside", filepath.Join(f.base, "hop"))
			configLinkReplace(t, f, "../hop/../storage")
		}, cause: "additional configuration path link is not allowed"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := newConfigLinkHome(t, true)
			tt.arrange(t, f)
			before := configLinkRefusalSnapshot(t, f)
			code, out, stderr := f.run(t.Context(), "doctor")
			prefix := fmt.Sprintf("model-gateway: ERROR: cannot use the Claude configuration directory %q: ", f.config)
			const remedy = "."
			matched := false
			for line := range strings.SplitSeq(stderr, "\n") {
				cause, hasPrefix := strings.CutPrefix(line, prefix)
				cause, hasRemedy := strings.CutSuffix(cause, remedy)
				if hasPrefix && hasRemedy && strings.Contains(cause, tt.cause) {
					matched = true
					break
				}
			}
			if code != 1 || !matched {
				t.Errorf("doctor exit=%d stdout=%q stderr=%q; want one line with %q, reason %q and remedy %q", code, out, stderr, prefix, tt.cause, remedy)
			}
			if diff := gocmp.Diff(before, configLinkRefusalSnapshot(t, f), gocmp.AllowUnexported(configLinkTreeEntry{})); diff != "" {
				t.Errorf("doctor changed the fixture (-before +after):\n%s", diff)
			}
		})
	}
}

func configLinkRefusalSnapshot(t *testing.T, f configLinkHome) map[string]configLinkTreeEntry {
	t.Helper()
	entries := configLinkSnapshot(t, f.base)
	if path := f.env["TMPDIR"]; entries[path].mode.IsDir() {
		entry := entries[path]
		entry.mtime = time.Time{}
		entries[path] = entry
	}
	return entries
}

func configLinkChmod(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func configLinkUnsafeAncestor(t *testing.T, f configLinkHome, mode fs.FileMode) {
	t.Helper()
	parent := filepath.Join(f.base, "writable")
	target := filepath.Join(parent, "storage")
	configLinkMkdir(t, target)
	configLinkChmod(t, parent, mode)
	configLinkReplace(t, f, target)
}

func TestConfigLinkSetupDescendants(t *testing.T) {
	tests := map[string]struct{ leaf, diagnostic string }{
		"error: gateway state cannot be a link":                       {leaf: "claude-model-gateway", diagnostic: "cannot verify model-gateway installation"},
		"error: stable install lock cannot be a link":                 {leaf: "claude-model-gateway/bin/.model-gateway-install.lock", diagnostic: ".model-gateway-install.lock"},
		"success: direct layout permits a preexisting owned bin link": {leaf: "claude-model-gateway/bin"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			for topologyName, topology := range configLinkTopologies(tt.leaf == "claude-model-gateway/bin", false) {
				t.Run(topologyName, func(t *testing.T) {
					linked := topology.linked
					f := newConfigLinkHome(t, linked)
					var started bool
					code, out, stderr := configLinkSetup(t, f, false, nil, &started)
					configLinkSuccess(t, code, out, stderr)
					if !started {
						t.Fatal("same-layout setup control did not reach start")
					}
					destination := filepath.Join(f.base, "destination")
					leaf := filepath.Join(f.physical, tt.leaf)
					configLinkMove(t, leaf, destination)
					configLinkSymlink(t, destination, leaf)
					switch tt.leaf {
					case "claude-model-gateway/bin":
						configLinkWrite(t, filepath.Join(destination, "claude-model-gateway"), configLinkPriorStable, 0o755)
					case "claude-model-gateway/bin/.model-gateway-install.lock":
						configLinkWrite(t, destination, "nonempty permanent lock sentinel\n", 0o600)
					}
					before := configLinkSnapshot(t, destination)
					var staged bool
					started = false
					code, out, stderr = configLinkSetup(t, f, false, func(string) { staged = true }, &started)
					if tt.leaf == "claude-model-gateway/bin" && !linked {
						configLinkSuccess(t, code, out, stderr)
						if !started || !staged {
							t.Errorf("setup did not pass through an owned direct bin: stage=%v start=%v", staged, started)
						}
						configLinkBytes(t, filepath.Join(destination, "claude-model-gateway"), configLinkFile(t, f.source, 0o700), 0o755)
						return
					}
					logicalLeaf := filepath.Join(f.config, tt.leaf)
					want := logicalLeaf + ":"
					if tt.leaf == "claude-model-gateway" {
						want = "cannot verify model-gateway installation at " + logicalLeaf + ":"
					}
					if code != 1 || started || staged || !strings.Contains(stderr, want) {
						t.Errorf("setup exit=%d stage=%v start=%v stdout=%q stderr=%q; want a refusal naming %q before staging", code, staged, started, out, stderr, want)
					}
					if target, err := os.Readlink(leaf); err != nil || target != destination {
						t.Errorf("refused link changed: %q %v", target, err)
					}
					configLinkUnchanged(t, destination, before)
					configLinkAbsent(t, filepath.Join(f.physicalGoGateway(), "lifecycle.lock"))
					if candidates, err := filepath.Glob(filepath.Join(f.physicalGoGateway(), "lifecycle.lock.candidate-*")); err != nil || len(candidates) != 0 {
						t.Errorf("setup left lifecycle candidates %v (%v)", candidates, err)
					}
				})
			}
		})
	}
}

func TestConfigLinkRegistryDescendants(t *testing.T) {
	tests := map[string]struct{ leaf string }{
		"error: registry link is rejected before writing a breadcrumb": {leaf: "toolshed/registry"},
		"error: toolshed link is rejected before writing a breadcrumb": {leaf: "toolshed"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			for topologyName, topology := range configLinkTopologies(false, false) {
				t.Run(topologyName, func(t *testing.T) {
					linked := topology.linked
					f := newConfigLinkHome(t, linked)
					f.installManifest(t)
					breadcrumb := filepath.Join(f.physical, "toolshed", "registry", "model-gateway.json")
					body := fmt.Sprintf(`{"schemaVersion":1,"name":"model-gateway","capabilities":["model-catalog"],"catalog":{"path":%q,"schemaVersion":4}}`, filepath.Join(f.logicalGoGateway(), "catalog.json"))
					configLinkWrite(t, breadcrumb, body, 0o600)
					leaf := filepath.Join(f.physical, tt.leaf)
					destination := filepath.Join(f.base, "registry-destination")
					configLinkMove(t, leaf, destination)
					configLinkSymlink(t, destination, leaf)
					before := configLinkRefusalSnapshot(t, f)
					code, out, stderr := f.run(t.Context(), "hook", "session-start")
					if code != 0 || out != "" || stderr != "" {
						t.Errorf("hook exit=%d stdout=%q stderr=%q; want silent success", code, out, stderr)
					}
					_, out, stderr = f.run(t.Context(), "doctor")
					if strings.Contains(out+stderr, "retired compatibility file") {
						t.Errorf("doctor reported a breadcrumb behind a descendant symlink: stdout=%q stderr=%q", out, stderr)
					}
					if diff := gocmp.Diff(before, configLinkRefusalSnapshot(t, f), gocmp.AllowUnexported(configLinkTreeEntry{})); diff != "" {
						t.Errorf("hook or doctor changed the fixture (-before +after):\n%s", diff)
					}
				})
			}
		})
	}
}

func TestConfigLinkUntrustedHome(t *testing.T) {
	tests := map[string]struct{ ancestor bool }{
		"error: writable home ancestor is refused before setup stages":     {ancestor: true},
		"error: group-writable home itself is refused before setup stages": {},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := newConfigLinkHome(t, true)
			untrusted := f.home
			if tt.ancestor {
				parent := filepath.Join(f.base, "home-route")
				configLinkMkdir(t, parent)
				configLinkMove(t, f.home, filepath.Join(parent, "home"))
				f.home = filepath.Join(parent, "home")
				f.config = filepath.Join(f.home, ".claude")
				f.env["HOME"], f.env["USERPROFILE"], f.env["CLAUDE_CONFIG_DIR"] = f.home, f.home, f.config
				configLinkReplace(t, f, f.physical)
				untrusted = parent
			}
			configLinkChmod(t, untrusted, 0o770)
			before := configLinkSnapshot(t, f.base)
			var started, staged bool
			code, out, stderr := configLinkSetup(t, f, false, func(string) { staged = true }, &started)
			if code != 1 || started || staged || !strings.Contains(stderr, "configuration path is not trusted") {
				t.Errorf("setup exit=%d stage=%v start=%v stdout=%q stderr=%q; want trust refusal on the home route", code, staged, started, out, stderr)
			}
			configLinkUnchanged(t, f.base, before)
		})
	}
}
