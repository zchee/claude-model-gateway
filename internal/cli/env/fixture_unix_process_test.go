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

//go:build process && unix

package env_test

import (
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	gocmp "github.com/google/go-cmp/cmp"
)

const (
	envCLITRestartLine   = "new Claude Code sessions now use this wiring. Restart Claude Code, then open /model to see the Codex rows.\n"
	envCLITLegacyRefusal = "model-gateway: legacy installation detected; keep using the Node plugin.\n"
)

type envCLITEntry struct {
	Mode       fs.FileMode
	Dev, Inode uint64
	Digest     string
	Target     string
}

type envCLITFixture struct {
	root           string
	home           string
	gatewayHome    string
	legacyHome     string
	proj           string
	userSettings   string
	localSettings  string
	sharedSettings string
	cacheRegistry  string
	configRegistry string
	launcher       string
	hosts          string
	registry       string
	modeConfig     string
	extraEnv       map[string]string
}

func envCLITNewFixture(t *testing.T) *envCLITFixture {
	t.Helper()
	root := envCLITTempBase(t)
	f := &envCLITFixture{
		root:           root,
		home:           filepath.Join(root, "home"),
		gatewayHome:    filepath.Join(root, "home", ".claude", "claude-model-gateway"),
		legacyHome:     filepath.Join(root, "home", ".claude", "model-gateway"),
		proj:           filepath.Join(root, "proj"),
		userSettings:   filepath.Join(root, "home", ".claude", "settings.json"),
		localSettings:  filepath.Join(root, "proj", ".claude", "settings.local.json"),
		sharedSettings: filepath.Join(root, "proj", ".claude", "settings.json"),
		cacheRegistry:  filepath.Join(root, "plugin-cache", "installed_plugins.json"),
		configRegistry: filepath.Join(root, "home", ".claude", "plugins", "installed_plugins.json"),
		launcher:       filepath.Join(root, "home", ".claude", "model-gateway", "model-gateway.js"),
		hosts:          filepath.Join(root, "hosts"),
		registry:       filepath.Join(root, "home", ".claude", "claude-model-gateway", "wired-projects.json"),
		modeConfig:     filepath.Join(root, "home", ".claude", "claude-model-gateway", "wiring.json"),
		extraEnv:       map[string]string{},
	}
	f.mkdir(t, f.home, 0o700)
	f.mkdir(t, f.proj, 0o700)
	return f
}

func (f *envCLITFixture) run(t *testing.T, args []string, flags map[string]bool) envCLITOutcome {
	t.Helper()
	return envCLITRun(t, f.root, f.extraEnv, args, flags, false)
}

func (f *envCLITFixture) mkdir(t *testing.T, dir string, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
}

func (f *envCLITFixture) writeFile(t *testing.T, path, content string, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func (f *envCLITFixture) readBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func (f *envCLITFixture) readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw := strings.TrimPrefix(string(f.readBytes(t, path)), "\xef\xbb\xbf")
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal %s: %v\nbody: %s", path, err, raw)
	}
	return doc
}

func (f *envCLITFixture) readEnvMap(t *testing.T, path string) map[string]any {
	t.Helper()
	doc := f.readJSON(t, path)
	raw, ok := doc["env"].(map[string]any)
	if !ok {
		return nil
	}
	return raw
}

func (f *envCLITFixture) readProjects(t *testing.T) []string {
	t.Helper()
	doc := f.readJSON(t, f.registry)
	list, ok := doc["projects"].([]any)
	if !ok {
		t.Fatalf("registry projects is %T, want []any", doc["projects"])
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("registry element is %T, want string", item)
		}
		out = append(out, s)
	}
	return out
}

func (f *envCLITFixture) tree(t *testing.T) map[string]envCLITEntry {
	t.Helper()
	out := map[string]envCLITEntry{}
	err := filepath.WalkDir(f.root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(f.root, path)
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("stat %s: missing Stat_t", path)
		}
		entry := envCLITEntry{Mode: info.Mode(), Dev: uint64(st.Dev), Inode: st.Ino}
		switch {
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			entry.Digest = hex.EncodeToString(sum[:])
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			entry.Target = target
		}
		out[rel] = entry
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", f.root, err)
	}
	return out
}

func (f *envCLITFixture) checkUnchanged(t *testing.T, label string, before map[string]envCLITEntry) {
	t.Helper()
	if diff := gocmp.Diff(before, f.tree(t)); diff != "" {
		t.Errorf("%s modified tree (-before +after):\n%s", label, diff)
	}
}

func (f *envCLITFixture) placeLegacyRegistry(t *testing.T) {
	t.Helper()
	const legacy = `{"plugins":{"model-gateway@eigenwise-toolshed":[{"version":"0.52.0","scope":"user","installPath":"/installs/0.52.0"}]}}`
	f.writeFile(t, f.cacheRegistry, legacy, 0o600)
}
