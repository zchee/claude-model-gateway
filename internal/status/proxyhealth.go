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

package status

import (
	"context"
	"io"
	"net"
	"net/http"
	"time"
)

const (
	// proxyHealthzTimeout bounds the one /healthz request, from the dial to the end of the body. The proxy answers it
	// from memory without asking any provider, so a running proxy answers in milliseconds.
	proxyHealthzTimeout = time.Second
	// maxProxyHealthzBody bounds the /healthz body read; the proxy's answer is a few bytes.
	maxProxyHealthzBody = 64 << 10
)

// proxyHealthzTransport carries the /healthz probe. Like the readiness check's transport it never consults the
// environment's proxy settings, keeps no idle connections and asks for no compressed body.
var proxyHealthzTransport = &http.Transport{
	Proxy:              nil,
	DialContext:        (&net.Dialer{}).DialContext,
	DisableKeepAlives:  true,
	DisableCompression: true,
}

// proxyHealthzAnswers reports whether the proxy at url answers its /healthz with 200 and a complete body within
// proxyHealthzTimeout. A redirect is not followed: the proxy never redirects its health route, so a redirect is no
// answer. An empty url is no answer.
func proxyHealthzAnswers(ctx context.Context, url string) bool {
	if url == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, proxyHealthzTimeout)
	defer cancel()
	client := &http.Client{
		Transport:     proxyHealthzTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "model-gateway")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxProxyHealthzBody+1))
	if err != nil || n > maxProxyHealthzBody {
		return false
	}
	return resp.StatusCode == http.StatusOK
}
