package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProbeRepeatedSuccessAndFailure(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			c.Close()
		}
	}()
	p := probeRequest{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Method: "tcp", Attempts: 3}
	engine := &tunnel{}
	got, e := engine.probe(t.Context(), p)
	if e != nil || got.Elapsed < 1 || len(got.Samples) != 3 {
		t.Fatalf("bad report %#v %v", got, e)
	}
	for _, ms := range got.Samples {
		if ms == nil || *ms < 1 {
			t.Fatalf("reachable listener: %#v", got)
		}
	}
	l.Close()
	got, e = engine.probe(t.Context(), p)
	if e != nil || len(got.Samples) != 3 || got.Samples[0] != nil || got.Reason == "" {
		t.Fatalf("closed port %#v %v", got, e)
	}
}
func TestAPIProbeResultAndCancellation(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	a := &app{token: "test-token", host: "127.0.0.1:49273", tunnel: &tunnel{}}
	r := httptest.NewRequest(http.MethodPost, "http://"+a.host+"/api/ping", strings.NewReader(`{"host":"127.0.0.1","port":`+strconv.Itoa(l.Addr().(*net.TCPAddr).Port)+`,"method":"tcp","attempts":2}`))
	r.Header.Set("X-Orbit-Token", a.token)
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	var v probeResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Samples) != 2 || v.Samples[1] == nil {
		t.Fatalf("API: status=%d %s", w.Code, w.Body)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	started := time.Now()
	_, _ = a.tunnel.probe(ctx, probeRequest{Host: "192.0.2.1", Port: 443, Method: "tcp", Attempts: 3})
	if time.Since(started) > time.Second {
		t.Fatal("cancelled probe blocked")
	}
}
func TestHTTPSLatencyAndStatus(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blocked" {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(204)
	}))
	defer origin.Close()
	for _, method := range []string{"GET", "HEAD"} {
		if ms, reason := httpSample(t.Context(), origin.Client(), method, origin.URL); ms == nil || reason != "" {
			t.Fatalf("%s: %v %s", method, ms, reason)
		}
	}
	if ms, reason := httpSample(t.Context(), origin.Client(), "GET", origin.URL+"/blocked"); ms != nil || !strings.Contains(reason, "403") {
		t.Fatalf("403: %v %s", ms, reason)
	}
}

type probeRoundTrip func(*http.Request) (*http.Response, error)

func (f probeRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPSProbeReportsClosedStreamWithoutRawError(t *testing.T) {
	c := &http.Client{Transport: probeRoundTrip(func(*http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("private marker: %w", io.ErrUnexpectedEOF)
	})}
	ms, reason := httpSample(t.Context(), c, http.MethodHead, "https://example.test/")
	if ms != nil || reason != "Proxy: соединение закрыто до ответа HTTPS" {
		t.Fatalf("unexpected classification: %q", reason)
	}
}
