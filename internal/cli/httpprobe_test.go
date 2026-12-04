package cli

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Gevatter-Tod/vshm/internal/config"
)

func TestIsPositiveStatus(t *testing.T) {
	for code, want := range map[int]bool{
		100: true, 200: true, 204: true, 301: true, 302: true, 399: true,
		400: false, 404: false, 500: false, 99: false, 600: false,
	} {
		if got := isPositiveStatus(code); got != want {
			t.Errorf("isPositiveStatus(%d) = %v, want %v", code, got, want)
		}
	}
}

func TestProbeHTTPStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		if r.URL.Path == "/final" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	code, err := probeHTTPStatus(context.Background(), srv.URL, 5*time.Second)
	if err != nil || code != 204 {
		t.Errorf("want 204, got code=%d err=%v", code, err)
	}

	// Redirects are not followed (matching the runtime http check): the
	// redirect response's own code is returned, not the final one.
	code, err = probeHTTPStatus(context.Background(), srv.URL+"/redirect", 0)
	if err != nil || code != 302 {
		t.Errorf("want redirect code 302 (not followed), got code=%d err=%v", code, err)
	}

	// A negative response is still an actual response (no error, code returned).
	code, err = probeHTTPStatus(context.Background(), srv.URL+"/missing", 0)
	if err != nil || code != 204 { // handler writes 204 for any other path
		t.Errorf("want 204, got code=%d err=%v", code, err)
	}

	if _, err := probeHTTPStatus(context.Background(), "ftp://example.com/", 0); err == nil {
		t.Error("want error for non-http scheme")
	}
	if _, err := probeHTTPStatus(context.Background(), "://bad", 0); err == nil {
		t.Error("want error for invalid URL")
	}
}

func TestProbeHTTPStatusConnError(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + l.Addr().String() + "/"
	l.Close()

	if _, err := probeHTTPStatus(context.Background(), dead, 0); err == nil {
		t.Fatal("want error for connection refused")
	}
}

func newProbePrompter(input string, out *bytes.Buffer) *prompter {
	return &prompter{r: bufio.NewReader(strings.NewReader(input)), out: out}
}

func TestAutodiscoverPositiveSingleURL(t *testing.T) {
	srv := newStatusServer(t, 204)
	var out bytes.Buffer
	p := newProbePrompter("", &out)
	check := &config.CheckConfig{CheckID: "c1", Type: "http", URL: srv.URL}

	code, err := autodiscoverExpectedStatus(context.Background(), check, p)
	if err != nil || code != 204 {
		t.Fatalf("want 204, got code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "autodiscovered expected_status = 204") {
		t.Errorf("notice missing: %q", out.String())
	}
}

func TestAutodiscoverPluralAgree(t *testing.T) {
	srv := newStatusServer(t, 301)
	var out bytes.Buffer
	p := newProbePrompter("", &out)
	check := &config.CheckConfig{CheckID: "c1", Type: "http", URLs: []string{srv.URL + "/a", srv.URL + "/b"}}

	code, err := autodiscoverExpectedStatus(context.Background(), check, p)
	if err != nil || code != 301 {
		t.Fatalf("want 301, got code=%d err=%v", code, err)
	}
}

func TestAutodiscoverPluralDisagreeNonInteractive(t *testing.T) {
	srv := newStatusServer(t, 200)
	other := newStatusServer(t, 204)
	var out bytes.Buffer
	p := newProbePrompter("", &out) // EOF: non-interactive
	check := &config.CheckConfig{CheckID: "c1", Type: "http", URLs: []string{srv.URL, other.URL}}

	code, err := autodiscoverExpectedStatus(context.Background(), check, p)
	if err != nil || code != 0 {
		t.Fatalf("want no learned code (0), got code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "test failed") || !strings.Contains(out.String(), "default 200") {
		t.Errorf("failure + fallback must be reported: %q", out.String())
	}
}

func TestAutodiscoverNegativeInteractiveManual(t *testing.T) {
	srv := newStatusServer(t, 404)
	var out bytes.Buffer
	p := newProbePrompter("301\n", &out)
	check := &config.CheckConfig{CheckID: "c1", Type: "http", URL: srv.URL}

	code, err := autodiscoverExpectedStatus(context.Background(), check, p)
	if err != nil || code != 301 {
		t.Fatalf("want manual 301, got code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "HTTP 404") || !strings.Contains(out.String(), "manually entered expected_status = 301") {
		t.Errorf("negative code and manual entry must be reported: %q", out.String())
	}
}

func TestAutodiscoverNegativeInteractiveAbort(t *testing.T) {
	srv := newStatusServer(t, 500)
	var out bytes.Buffer
	p := newProbePrompter("abort\n", &out)
	check := &config.CheckConfig{CheckID: "c1", Type: "http", URL: srv.URL}

	_, err := autodiscoverExpectedStatus(context.Background(), check, p)
	if err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("want abort error, got %v", err)
	}
}

func TestAutodiscoverRepromptsInvalidManualInput(t *testing.T) {
	srv := newStatusServer(t, 404)
	var out bytes.Buffer
	p := newProbePrompter("abc\n99\n250\n", &out)
	check := &config.CheckConfig{CheckID: "c1", Type: "http", URL: srv.URL}

	code, err := autodiscoverExpectedStatus(context.Background(), check, p)
	if err != nil || code != 250 {
		t.Fatalf("want 250 after re-prompts, got code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "invalid input") {
		t.Errorf("re-prompt notice missing: %q", out.String())
	}
}

func TestAutodiscoverConnErrorEOF(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + l.Addr().String() + "/"
	l.Close()

	var out bytes.Buffer
	p := newProbePrompter("", &out) // EOF: non-interactive
	check := &config.CheckConfig{CheckID: "c1", Type: "http", URL: dead}

	code, err := autodiscoverExpectedStatus(context.Background(), check, p)
	if err != nil || code != 0 {
		t.Fatalf("want no learned code on conn error, got code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "no HTTP response") {
		t.Errorf("conn error must be reported: %q", out.String())
	}
}
