package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The CI step publishes only lines emitted through this helper. Keep its
// arguments limited to our labels, numeric results, and fixed probe states.
func diagnosticResult(profile int, format string, args ...any) {
	fmt.Printf("ORBIT_DIAG_RESULT profile %d: %s\n", profile, fmt.Sprintf(format, args...))
}

// Keep only fixed error categories. Never retain more than one unfinished line
// from Xray, and do not include the line itself in any report.
type liveCoreDiagnostics struct {
	mu         sync.Mutex
	partial    string
	categories map[string]bool
}

var coreErrorCategories = []struct{ text, category string }{
	{"websocket: bad handshake", "WebSocket upgrade rejected"},
	{"reality: processed invalid connection", "REALITY authentication failed"},
	{"x509:", "upstream certificate validation failed"},
	{"tls: handshake failure", "upstream TLS handshake failed"},
	{"certificate verification", "upstream certificate validation failed"},
	{"no such host", "upstream DNS lookup failed"},
	{"connection refused", "upstream connection refused"},
	{"connection reset by peer", "upstream reset the connection"},
	{"i/o timeout", "upstream I/O timeout"},
	{"failed to dial grpc", "gRPC transport failed"},
	{"failed to dial websocket", "WebSocket transport failed"},
	{"failed to find an available destination", "no usable upstream destination"},
	{"failed to read response header", "upstream returned no VLESS response"},
	{"failed to process outbound traffic", "core reported an outbound error"},
	{"tunneling request to", "core started a VLESS request"},
	{"request to method [connect]", "core received HTTP CONNECT"},
}

func (d *liveCoreDiagnostics) scan(line string) {
	line = strings.ToLower(line)
	for _, e := range coreErrorCategories {
		if strings.Contains(line, e.text) {
			d.categories[e.category] = true
		}
	}
}

func (d *liveCoreDiagnostics) Write(b []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	text := string(b)
	for {
		line, rest, ok := strings.Cut(text, "\n")
		if !ok {
			break
		}
		d.scan(d.partial + line)
		d.partial = ""
		text = rest
	}
	d.partial += text
	if len(d.partial) > 2048 {
		d.scan(d.partial)
		d.partial = d.partial[len(d.partial)-128:]
	}
	return len(b), nil
}

func (d *liveCoreDiagnostics) report(id int, label string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.scan(d.partial)
	for _, e := range coreErrorCategories {
		if d.categories[e.category] {
			diagnosticResult(id, "%s, core: %s", label, e.category)
			delete(d.categories, e.category)
		}
	}
}

func TestLiveCoreDiagnosticClassifiesSplitLines(t *testing.T) {
	d := &liveCoreDiagnostics{categories: make(map[string]bool)}
	_, _ = d.Write([]byte("hidden.invalid websocket: bad hand"))
	_, _ = d.Write([]byte("shake\nanything not recognized\n"))
	if len(d.categories) != 1 || !d.categories["WebSocket upgrade rejected"] || d.partial != "" {
		t.Fatal("expected a fixed category without retaining completed messages")
	}
}

// Opt-in diagnostic for GitHub Actions. Never print raw errors from the core,
// dialer or parser, and never persist a profile to disk.
func TestPrivateProfileConnectivity(t *testing.T) {
	binary := os.Getenv("ORBIT_LIVE_CORE")
	if binary == "" {
		t.Skip("opt-in private diagnostic")
	}
	var configs [3]string
	for i := range configs {
		key := fmt.Sprintf("ORBIT_LIVE_PROFILE_%d", i+1)
		configs[i] = os.Getenv(key)
		if err := os.Unsetenv(key); err != nil {
			t.Fatal("could not clear profile from child process environment")
		}
	}
	if configs == [3]string{} {
		for i := range configs {
			diagnosticResult(i+1, "secret missing; no network check performed")
		}
		t.FailNow()
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i, target := range []string{defaultProbeURL, backupProbeURL, "https://github.com/robots.txt"} {
		ms, why := httpSample(t.Context(), client, "HEAD", target)
		for j := range configs {
			if ms != nil {
				diagnosticResult(j+1, "runner direct target %d: %d ms", i+1, *ms)
			} else {
				diagnosticResult(j+1, "runner direct target %d: %s", i+1, why)
			}
		}
	}
	// A public-target control through Xray's user-independent direct outbound.
	control := Profile{Config: obj{"outbounds": []any{obj{"protocol": "freedom"}}}}
	checkPrivateHTTPS(t, 1, binary, control, false, "control (Xray HTTP proxy, direct outbound)", false)
	previous := os.Getenv("ORBIT_DIAG_PREVIOUS_CORE")
	for i, raw := range configs {
		id := i + 1
		t.Run(strconv.Itoa(id), func(t *testing.T) {
			t.Parallel()
			if raw == "" {
				diagnosticResult(id, "secret missing; no network check performed")
				t.FailNow()
			}
			result, err := parseImport(raw)
			if err != nil || len(result.Profiles) != 1 {
				diagnosticResult(id, "expected exactly one supported Xray profile")
				t.FailNow()
			}
			p := result.Profiles[0]
			var count int
			for _, raw := range array(p.Config["outbounds"]) {
				o := object(raw)
				if auxiliaryProtocol(str(o["protocol"])) {
					continue
				}
				count++
				s := object(o["settings"])
				for _, key := range []string{"vnext", "servers"} {
					if l := array(s[key]); len(l) != 0 {
						s = object(l[0])
						break
					}
				}
				addr := net.JoinHostPort(strings.Trim(str(s["address"]), "[]"), strconv.Itoa(portNumber(s["port"])))
				ms, detail := dialSample(t.Context(), addr)
				if ms != nil {
					diagnosticResult(id, "node %d TCP: %d ms", count, *ms)
				} else {
					// dialSample returns fixed text, not the original error.
					diagnosticResult(id, "node %d TCP: %s", count, detail)
				}
			}
			if !checkPrivateHTTPS(t, id, binary, p, true, "full routing (can choose direct or balanced routes)", true) {
				diagnosticResult(id, "no HTTPS response with profile routing enabled")
				t.Fail()
			}
			if !checkPrivateHTTPS(t, id, binary, p, false, "first node only (Orbit ping)", true) && previous != "" {
				checkPrivateHTTPS(t, id, previous, p, false, "first node with Xray 26.10.31", false)
			}
			node := 0
			for _, raw := range array(p.Config["outbounds"]) {
				if auxiliaryProtocol(str(object(raw)["protocol"])) {
					continue
				}
				node++
				if node < 2 || node > 3 {
					continue
				}
				single, err := fromConfig(obj{"outbounds": []any{raw}})
				if err != nil {
					diagnosticResult(id, "node %d HTTPS: config rejected", node)
					continue
				}
				checkPrivateHTTPS(t, id, binary, single, false, fmt.Sprintf("node %d only", node), false)
			}
		})
	}
}

func checkPrivateHTTPS(t *testing.T, id int, binary string, profile Profile, routing bool, label string, includeGet bool) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	diagnostics := &liveCoreDiagnostics{categories: make(map[string]bool)}
	defer diagnostics.report(id, label)
	cmd, done, port, err := launchCoreWithDiagnostics(ctx, binary, profile, routing, "proxy", diagnostics)
	if err != nil {
		diagnosticResult(id, "%s: Xray startup failed", label)
		return false
	}
	defer stopCore(cmd, done, "proxy")
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true, TLSHandshakeTimeout: 4 * time.Second}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var passed bool
	methods := []string{http.MethodHead}
	if includeGet {
		methods = append(methods, http.MethodGet)
	}
	for _, method := range methods {
		for i, target := range []string{defaultProbeURL, backupProbeURL, "https://github.com/robots.txt"} {
			var dialed, siteTLS atomic.Bool
			trace := &httptrace.ClientTrace{
				ConnectDone: func(_, _ string, err error) {
					if err == nil {
						dialed.Store(true)
					}
				},
				TLSHandshakeStart: func() { siteTLS.Store(true) },
			}
			ms, detail := httpSample(httptrace.WithClientTrace(ctx, trace), client, method, target)
			if ms != nil {
				diagnosticResult(id, "%s: %s target %d: %d ms", label, method, i+1, *ms)
				passed = true
			} else {
				// httpSample also returns only a fixed category or status code.
				switch {
				case siteTLS.Load():
					detail += "; after CONNECT, site TLS started"
				case dialed.Load():
					detail += "; local socket reached, CONNECT not completed"
				default:
					detail += "; no local socket connection"
				}
				diagnosticResult(id, "%s: %s target %d: %s", label, method, i+1, detail)
			}
		}
	}
	return passed
}
