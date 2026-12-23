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

package models

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zchee/claude-model-gateway/internal/cli/cmdctx"
	"github.com/zchee/claude-model-gateway/internal/grok"
	"github.com/zchee/claude-model-gateway/internal/jsonx"
	"github.com/zchee/claude-model-gateway/internal/paths"
	"github.com/zchee/claude-model-gateway/internal/readiness"
)

// statusWaitDelay bounds how long a status command's output pipes are drained after it ended.
const statusWaitDelay = 500 * time.Millisecond

// credential names the sign-in a row needs. Grok rows need one of two: the gateway's own Grok backend uses the Grok
// CLI's sign-in, and the rows the proxy serves use the proxy's.
type credential struct {
	provider string
	grokCLI  bool
}

func (c credential) String() string {
	if c.grokCLI {
		return "grok (Grok CLI)"
	}
	return c.provider
}

// hiddenProvider is one sign-in that is missing and the number of rows left out for it.
type hiddenProvider struct {
	credential credential
	rows       int
}

// rowCredential returns the sign-in the row needs, or false when there is none to check. Claude Code signs in to
// Anthropic itself. Local, LM Studio and vLLM rows come from a server's live answer and have no sign-in of their own.
func rowCredential(row jsonx.WireValue) (credential, bool) {
	provider := rowProvider(row)
	switch provider {
	case "", "anthropic", "local", "lmstudio", "vllm":
		return credential{}, false
	case "grok":
		m := defaultResolver.Resolve(rowID(row))
		return credential{provider: provider, grokCLI: m != nil && m.Transport == "grok"}, true
	}
	return credential{provider: provider}, true
}

func rowID(row jsonx.WireValue) string {
	for _, m := range row.Members {
		if unitsEqual(m.Name, "id") {
			return rowText(m.Value)
		}
	}
	return ""
}

// hideSignedOut removes the rows whose sign-in is known to be missing and reports what it removed, in listing order.
// A row stays when its sign-in could not be checked, so a failed or slow check never hides a usable model, and a
// document that is not a listing is returned unchanged.
func hideSignedOut(ctx context.Context, call cmdctx.Call, doc jsonx.WireValue) (jsonx.WireValue, []hiddenProvider) {
	index, ok := listingIndex(doc)
	if !ok {
		return doc, nil
	}
	var found []hiddenProvider
	for _, row := range doc.Members[index].Value.Elements {
		c, ok := rowCredential(row)
		if !ok {
			continue
		}
		i := slices.IndexFunc(found, func(h hiddenProvider) bool { return h.credential == c })
		if i < 0 {
			i = len(found)
			found = append(found, hiddenProvider{credential: c})
		}
		found[i].rows++
	}
	if len(found) == 0 {
		return doc, nil
	}
	missing := signInChecker(call)
	if missing == nil {
		return doc, nil
	}

	// Each check starts a process that takes about a second, so they run side by side.
	signedOut := make([]bool, len(found))
	var wg sync.WaitGroup
	for i, h := range found {
		wg.Go(func() { signedOut[i] = missing(ctx, h.credential) })
	}
	wg.Wait()

	var hidden []hiddenProvider
	for i, h := range found {
		if signedOut[i] {
			hidden = append(hidden, h)
		}
	}
	if len(hidden) == 0 {
		return doc, nil
	}
	filtered, _ := filterListing(doc, func(row jsonx.WireValue) bool {
		c, ok := rowCredential(row)
		return !ok || !slices.ContainsFunc(hidden, func(h hiddenProvider) bool { return h.credential == c })
	})
	return filtered, hidden
}

// signInChecker returns a function that reports whether a sign-in is known to be missing. It returns nil when the
// state directory is refused or holds no proxy: nothing can then be said about the gateway that answered.
func signInChecker(call cmdctx.Call) func(context.Context, credential) bool {
	if err := call.BindStateDir(call.Cwd, nil); err != nil {
		return nil
	}
	stateDir, err := call.Paths.StateDir()
	if err != nil {
		return nil
	}
	binary := paths.ProxyBinary(stateDir)
	if info, err := os.Stat(binary); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	configDir, _ := call.Paths.ProxyConfigDir()
	grokHome, grokErr := call.Paths.GrokHome()
	var environ []string
	if call.Environ != nil {
		environ = call.Environ()
	}
	opts := readiness.ProviderAuthOptions{
		Lookup:      call.Lookup,
		ConfigDir:   configDir,
		ProxyBinary: binary,
		RunProviderStatus: func(ctx context.Context, binary string, args []string) (int, bool, error) {
			return readiness.RunProviderStatus(ctx, binary, args, environ, statusWaitDelay)
		},
	}
	return func(ctx context.Context, c credential) bool {
		if c.grokCLI {
			return grokErr == nil && grok.CheckAuth(filepath.Join(grokHome, "auth.json")) != nil
		}
		return readiness.ProviderAuthState(ctx, c.provider, opts) == "auth-missing"
	}
}

// hiddenNotice names the providers whose rows were left out. The check reads this command's environment, so a key
// that only the gateway's environment holds looks missing here; --all shows the rows in that case too.
func hiddenNotice(hidden []hiddenProvider) string {
	names := make([]string, len(hidden))
	for i, h := range hidden {
		names[i] = h.credential.String() + " " + strconv.Itoa(h.rows)
	}
	return "model-gateway: models not listed because their provider has no sign-in: " +
		strings.Join(names, ", ") + ". Run doctor for how to sign in, or models --all to list them.\n"
}
