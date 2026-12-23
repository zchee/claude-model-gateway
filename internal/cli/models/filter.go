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
	"errors"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/zchee/claude-model-gateway/internal/jsonx"
	"github.com/zchee/claude-model-gateway/internal/policy"
	"github.com/zchee/claude-model-gateway/internal/proxymodels"
)

var (
	errUsage           = errors.New("usage: models [<provider>] [--provider <provider>] [--all]")
	errInvalidProvider = errors.New("invalid provider: expected a provider name such as anthropic, codex, grok, vertex, gemini, ollama, orcarouter, or vllm")
)

var defaultResolver = policy.NewResolver(policy.ResolverInputs{})

var knownProviders = []string{
	"anthropic",
	"codex",
	"cursor",
	"gemini",
	"grok",
	"kimi",
	"lmstudio",
	"local",
	"muse",
	"ollama",
	"opencode",
	"orcarouter",
	"vertex",
	"vllm",
}

// parseArgs returns the requested provider, or "" for every provider, and whether --all asks for the rows of
// providers without a sign-in too.
func parseArgs(args []string) (provider string, all bool, err error) {
	hasProvider := false
	setProvider := func(raw string) error {
		if hasProvider {
			return errUsage
		}
		normalized, ok := normalizeProvider(raw)
		if !ok {
			return errInvalidProvider
		}
		provider = normalized
		hasProvider = true
		return nil
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			continue
		case arg == "--all":
			all = true
		case arg == "--provider":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return "", false, errUsage
			}
			i++
			if err := setProvider(args[i]); err != nil {
				return "", false, err
			}
		case strings.HasPrefix(arg, "--provider="):
			raw := strings.TrimPrefix(arg, "--provider=")
			if err := setProvider(raw); err != nil {
				return "", false, err
			}
		case strings.HasPrefix(arg, "-"):
			return "", false, errUsage
		default:
			if err := setProvider(arg); err != nil {
				return "", false, err
			}
		}
	}
	return provider, all, nil
}

func normalizeProvider(raw string) (string, bool) {
	raw = strings.TrimSuffix(raw, "/")
	if raw == "" {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := range len(raw) {
		c := raw[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	p := b.String()
	if !isCanonicalProvider(p) {
		return "", false
	}
	return p, true
}

func isCanonicalProvider(s string) bool {
	if s == "" || s[0] == '-' {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// listingIndex returns the index of the member that holds the rows, or false when doc is not a listing.
func listingIndex(doc jsonx.WireValue) (int, bool) {
	if doc.Kind != '{' {
		return 0, false
	}
	i := slices.IndexFunc(doc.Members, func(m jsonx.Member) bool { return unitsEqual(m.Name, "data") })
	return i, i >= 0 && doc.Members[i].Value.Kind == '['
}

// filterListing returns doc with only the rows keep accepts, or false when doc is not a listing.
func filterListing(doc jsonx.WireValue, keep func(row jsonx.WireValue) bool) (jsonx.WireValue, bool) {
	dataIndex, ok := listingIndex(doc)
	if !ok {
		return jsonx.WireValue{}, false
	}
	var kept []jsonx.WireValue
	for _, el := range doc.Members[dataIndex].Value.Elements {
		if keep(el) {
			kept = append(kept, el)
		}
	}
	members := slices.Clone(doc.Members)
	members[dataIndex].Value = jsonx.WireValue{Kind: '[', Elements: kept}
	return jsonx.WireValue{Kind: '{', Members: members}, true
}

func rowProvider(row jsonx.WireValue) string {
	if row.Kind != '{' {
		return ""
	}
	var idVal, dnVal jsonx.WireValue
	for _, m := range row.Members {
		switch {
		case unitsEqual(m.Name, "id"):
			idVal = m.Value
		case unitsEqual(m.Name, "display_name"):
			dnVal = m.Value
		}
	}
	id := rowText(idVal)
	if id == "" {
		return ""
	}
	var displayName string
	var hasDisplayName bool
	if dnVal.Kind == '"' {
		displayName, hasDisplayName = wellFormed(dnVal.Text)
	}

	bare := strings.TrimSuffix(id, "[1m]")
	if bare == "claude-codex-auto" || strings.HasPrefix(bare, "claude-codex-gpt-") || strings.HasPrefix(bare, "claude-gpt-") || strings.HasPrefix(bare, "gpt-") {
		return "codex"
	}
	if strings.HasPrefix(bare, "claude-grok-") || strings.HasPrefix(bare, "grok-") {
		return "grok"
	}

	pickerPart := strings.TrimPrefix(bare, "claude-")
	if hasDisplayName {
		if modelPart, suffix, ok := strings.CutLast(displayName, " ("); ok {
			if label, ok := strings.CutSuffix(suffix, ")"); ok {
				if modelPart == pickerPart || strings.ReplaceAll(modelPart, "claude-fable-", "fable-") == pickerPart {
					if p, ok := providerFromLabel(label); ok {
						return p
					}
				}
			}
		}
	}

	if ns, rest, ok := strings.Cut(pickerPart, "/"); ok && rest != "" && isCanonicalProvider(ns) {
		return ns
	}
	if pickerPart != "anthropic" {
		if m := defaultResolver.ResolveBackend(pickerPart); m != nil && m.Backend != "" {
			return m.Backend
		}
	}
	if (strings.HasPrefix(bare, "claude-") && len(bare) > len("claude-")) || (strings.HasPrefix(bare, "anthropic-") && len(bare) > len("anthropic-")) {
		return "anthropic"
	}
	return ""
}

// rowText returns a well-formed string value, or "".
func rowText(value jsonx.WireValue) string {
	if value.Kind != '"' {
		return ""
	}
	text, _ := wellFormed(value.Text)
	return text
}

func providerFromLabel(label string) (string, bool) {
	switch label {
	case "", "Proxy":
		return "", false
	case "Gemini API":
		return "gemini", true
	case "LM Studio":
		return "lmstudio", true
	case "Local GGUF":
		return "local", true
	case "Ollama Cloud":
		return "ollama", true
	case "OpenCode":
		return "opencode", true
	case "OrcaRouter":
		return "orcarouter", true
	case "Vertex AI":
		return "vertex", true
	case "vLLM":
		return "vllm", true
	case "Codex":
		return "codex", true
	case "Grok":
		return "grok", true
	case "Anthropic":
		return "anthropic", true
	}
	p := label
	if p[0] >= 'A' && p[0] <= 'Z' {
		p = string(p[0]+('a'-'A')) + p[1:]
	}
	if !isCanonicalProvider(p) {
		return "", false
	}
	if proxymodels.ProviderLabel(p) == label || p == label {
		return p, true
	}
	return "", false
}

func unitsEqual(units []uint16, s string) bool {
	if len(units) != len(s) {
		return false
	}
	for i, u := range units {
		if u != uint16(s[i]) {
			return false
		}
	}
	return true
}

func wellFormed(units []uint16) (string, bool) {
	var b strings.Builder
	b.Grow(len(units))
	for i := 0; i < len(units); i++ {
		r := rune(units[i])
		if utf16.IsSurrogate(r) {
			if i+1 == len(units) {
				return "", false
			}
			if r = utf16.DecodeRune(r, rune(units[i+1])); r == utf8.RuneError {
				return "", false
			}
			i++
		}
		b.WriteRune(r)
	}
	return b.String(), true
}

// CompleteArgs provides shell completion candidates for the models command.
func CompleteArgs(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	var hasProvider, hasJSON, hasAll bool
	expectProviderValue := false
	for _, arg := range args {
		if expectProviderValue {
			hasProvider = true
			expectProviderValue = false
			continue
		}
		switch {
		case arg == "--json":
			hasJSON = true
		case arg == "--all":
			hasAll = true
		case arg == "--provider":
			expectProviderValue = true
		case strings.HasPrefix(arg, "--provider="):
			hasProvider = true
		case !strings.HasPrefix(arg, "-"):
			hasProvider = true
		}
	}

	if expectProviderValue {
		return providerCompletions("", toComplete), cobra.ShellCompDirectiveNoFileComp
	}
	if valuePrefix, ok := strings.CutPrefix(toComplete, "--provider="); ok {
		return providerCompletions("--provider=", valuePrefix), cobra.ShellCompDirectiveNoFileComp
	}
	if strings.HasPrefix(toComplete, "-") {
		var comps []cobra.Completion
		if !hasProvider && strings.HasPrefix("--provider", toComplete) {
			comps = append(comps, cobra.CompletionWithDesc("--provider", "Filter models by provider"))
		}
		if !hasJSON && strings.HasPrefix("--json", toComplete) {
			comps = append(comps, cobra.CompletionWithDesc("--json", "Route log output to stderr"))
		}
		if !hasAll && strings.HasPrefix("--all", toComplete) {
			comps = append(comps, cobra.CompletionWithDesc("--all", "Include providers that are not signed in"))
		}
		return comps, cobra.ShellCompDirectiveNoFileComp
	}
	if hasProvider {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return providerCompletions("", toComplete), cobra.ShellCompDirectiveNoFileComp
}

func providerCompletions(flagPrefix, matchPrefix string) []cobra.Completion {
	comps := make([]cobra.Completion, 0, len(knownProviders))
	for _, p := range knownProviders {
		if strings.HasPrefix(p, matchPrefix) {
			comps = append(comps, cobra.CompletionWithDesc(flagPrefix+p, providerDescription(p)))
		}
	}
	return comps
}

func providerDescription(provider string) string {
	if provider == "anthropic" {
		return "Anthropic"
	}
	return proxymodels.ProviderLabel(provider)
}
