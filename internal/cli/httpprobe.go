package cli

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Gevatter-Tod/vshm/internal/config"
)

// probeTimeoutDefault is the probe timeout when the check has no explicit
// timeout override (matches the http check's default timeout).
const probeTimeoutDefault = 10 * time.Second

// probeHTTPStatus performs a GET against rawURL and returns the status code
// of the response actually received for that URL: redirects are not followed
// (http.ErrUseLastResponse), matching the runtime http check, so a redirect
// yields the redirect code itself (e.g. 301), not the final one. TLS is
// verified. Only an actual HTTP response produces a code — a connection
// error, timeout or non-http(s) URL yields an error and no code, so no bogus
// baseline can be learned from them.
func probeHTTPStatus(ctx context.Context, rawURL string, timeout time.Duration) (int, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0, fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return 0, fmt.Errorf("invalid scheme %q (http:// or https:// required)", scheme)
	}
	if timeout <= 0 {
		timeout = probeTimeoutDefault
	}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: false},
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse // Reject redirects, like the runtime http check
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to create request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("no HTTP response: %w", err)
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// isPositiveStatus reports whether code is a positive response code (1xx-3xx,
// e.g. 200, 204, 301, 302); 4xx/5xx are negative (e.g. 404).
func isPositiveStatus(code int) bool {
	return code >= 100 && code < 400
}

// autodiscoverExpectedStatus probes the target URL(s) of an http check that
// was configured without an explicit expected_status (issue #5). When every
// URL answers with an actual HTTP response and all agree on one positive
// status code, that code is adopted as the expected one and later written
// into the .toml config. If any URL answers with a negative code (e.g. 404)
// or gives no response (connection error/timeout), the test is reported as
// failed and no baseline is learned: interactively the user may then abort
// the configuration of this check or enter the code manually; in a
// non-interactive run the check is added without expected_status (runtime
// default 200). It returns the status to configure (0 = none learned).
func autodiscoverExpectedStatus(ctx context.Context, check *config.CheckConfig, p *prompter) (int, error) {
	urls := check.URLs
	if len(urls) == 0 {
		urls = []string{check.URL}
	}
	timeout := probeTimeoutDefault
	if d, err := time.ParseDuration(check.Timeout); err == nil && d > 0 && d <= 300*time.Second {
		timeout = d
	}

	codes := map[int]int{}
	var failures []string
	for _, u := range urls {
		code, err := probeHTTPStatus(ctx, u, timeout)
		switch {
		case err != nil:
			failures = append(failures, fmt.Sprintf("%s: %v", u, err))
		case !isPositiveStatus(code):
			failures = append(failures, fmt.Sprintf("%s: HTTP %d", u, code))
		default:
			codes[code]++
		}
	}

	if len(failures) == 0 && len(codes) == 1 {
		for code := range codes {
			fmt.Fprintf(p.out, "autodiscovered expected_status = %d (from %s)\n", code, urls[0])
			return code, nil
		}
	}

	for _, f := range failures {
		fmt.Fprintf(p.out, "probe failed: %s\n", f)
	}
	fmt.Fprintf(p.out, "http check %q: test failed against the live endpoint, no expected_status learned\n", check.CheckID)
	code, abort, ok, err := p.askManualStatusOrAbort()
	if err != nil {
		return 0, err
	}
	if abort {
		return 0, fmt.Errorf("aborted: http check %q not configured (probe failed, no expected_status learned)", check.CheckID)
	}
	if ok {
		fmt.Fprintf(p.out, "using manually entered expected_status = %d\n", code)
		return code, nil
	}
	fmt.Fprintln(p.out, "continuing without expected_status (runtime default 200 applies)")
	return 0, nil
}

// askManualStatusOrAbort asks for a manual expected status after a failed
// probe; "abort" stops the configuration of the check. In a non-interactive
// run (input exhausted) it returns ok=false so the caller proceeds without a
// learned baseline instead of storing a bogus one.
func (p *prompter) askManualStatusOrAbort() (code int, abort bool, ok bool, err error) {
	for {
		v, err := p.ask(`expected HTTP status manually, or "abort" to stop configuring this check`, "")
		if err != nil {
			return 0, false, false, err
		}
		if p.eof && v == "" {
			return 0, false, false, nil
		}
		if v == "abort" || v == "a" {
			return 0, true, false, nil
		}
		n, convErr := strconv.Atoi(v)
		if convErr != nil || n < 100 || n > 599 {
			if p.eof {
				return 0, false, false, fmt.Errorf("unexpected end of input")
			}
			fmt.Fprintf(p.out, "invalid input %q (enter 100-599, or \"abort\")\n", v)
			continue
		}
		return n, false, true, nil
	}
}
