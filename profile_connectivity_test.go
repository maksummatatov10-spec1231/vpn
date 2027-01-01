package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const diagnosticYouTubeURL = "https://www.youtube.com/"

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
	{"failed to decode response header", "upstream VLESS response header was not decoded"},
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
	if ms, why := httpSample(t.Context(), client, http.MethodGet, diagnosticYouTubeURL); ms != nil {
		diagnosticResult(1, "YouTube direct GET: %d ms", *ms)
	} else {
		diagnosticResult(1, "YouTube direct GET: %s", why)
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
			if id == 1 {
				checkResolvedEndpoints(t, binary, p)
			}
			// Run the rollback candidate first so its results survive the CI
			// annotation limit, regardless of the current core's result.
			if previous != "" {
				matchedRoute := checkPrivateHTTPS(t, id, previous, p, true, "full routing with Happ 4.8.0 core", true)
				matchedNode := checkPrivateHTTPS(t, id, previous, p, false, "first node with Happ 4.8.0 core", false)
				diagnosticResult(id, "Happ 4.8.0 core: routed HTTPS=%t; first-node HTTPS=%t", matchedRoute, matchedNode)
			}
			// Compare the original inbound behavior on the same runner and core.
			// Only the local listen address and port are replaced. Unrelated
			// original listeners and unsafe top-level fields are never loaded.
			for _, proto := range []string{"socks", "http"} {
				build := originalProfileListener(raw, p, proto)
				if build == nil {
					diagnosticResult(id, "original %s baseline: no safe matching inbound", proto)
					continue
				}
				scheme := "http"
				if proto == "socks" {
					scheme = "socks5h"
				}
				checkPrivateCore(t, id, binary, "original "+proto+" inbound", scheme, true, build)
			}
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
			checkPrivateHTTPS(t, id, binary, p, false, "first node only", true)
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

// Try one OS-resolved address per family for each eligible AutoSelect server.
// Do not change any transport parameters, authentication or certificate identity.
// The runner publishes only node/family/result, never the queried host or IP.
func checkResolvedEndpoints(t *testing.T, binary string, profile Profile) {
	t.Helper()
	for i, value := range array(profile.Config["outbounds"]) {
		if i >= 3 {
			break
		}
		o := object(value)
		stream := object(o["streamSettings"])
		header := object(object(stream["tcpSettings"])["header"])
		if raw := object(object(stream["rawSettings"])["header"]); raw != nil {
			header = raw
		}
		peers := array(object(o["settings"])["vnext"])
		if str(o["protocol"]) != "vless" || str(stream["security"]) != "reality" ||
			(str(stream["network"]) != "tcp" && str(stream["network"]) != "raw") ||
			str(object(stream["realitySettings"])["serverName"]) == "" ||
			(str(header["type"]) != "" && str(header["type"]) != "none") || len(peers) != 1 {
			continue
		}
		host := str(object(peers[0])["address"])
		if _, err := netip.ParseAddr(host); err == nil || !validHost(host) || strings.Contains(host, ":") {
			continue
		}
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		cancel()
		if err != nil {
			diagnosticResult(1, "YouTube pre-resolved node %d: system DNS returned no IP", i+1)
			continue
		}
		seen := map[bool]bool{}
		for _, addr := range addresses {
			addr = addr.Unmap()
			if !addr.IsGlobalUnicast() || seen[addr.Is4()] {
				continue
			}
			seen[addr.Is4()] = true
			family := 6
			if addr.Is4() {
				family = 4
			}
			candidate := obj{}
			b, err := json.Marshal(o)
			if err != nil || json.Unmarshal(b, &candidate) != nil {
				continue
			}
			object(array(object(candidate["settings"])["vnext"])[0])["address"] = addr.String()
			p, err := fromConfig(obj{"outbounds": []any{candidate}})
			if err != nil {
				continue
			}
			label := fmt.Sprintf("pre-resolved node %d IPv%d", i+1, family)
			checkPrivateHTTPS(t, 1, binary, p, false, label, false)
		}
	}
}

// Reuse validated outbound and routing data, with exactly one inert local
// listener derived from the original input. No imported ports or services run.
func originalProfileListener(raw string, p Profile, proto string) func(int) obj {
	var source obj
	if json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(raw), "\uFEFF")), &source) != nil {
		return nil
	}
	for _, value := range array(source["inbounds"]) {
		original := object(value)
		if str(original["protocol"]) != proto || (proto != "http" && proto != "socks") {
			continue
		}
		if !safeFields(original["sniffing"], 0) || !safeFields(original["settings"], 0) {
			return nil
		}
		return func(port int) obj {
			config := obj{}
			for _, key := range []string{"outbounds", "dns", "routing", "observatory", "burstObservatory"} {
				if value := p.Config[key]; value != nil {
					config[key] = value
				}
			}
			in := obj{"listen": "127.0.0.1", "port": port, "protocol": proto}
			for _, key := range []string{"tag", "sniffing", "settings"} {
				if value := original[key]; value != nil {
					in[key] = value
				}
			}
			config["inbounds"] = []any{in}
			return config
		}
	}
	return nil
}

// A plain public HTTP request is a diagnostic, not a ping success. It
// distinguishes failure to relay any HTTP response from failure specific to
// TLS on the destination leg. Use the original SOCKS listener: sending an
// absolute URI to the local HTTP listener could produce its own HTTP error.
func plainHTTPThroughCore(ctx context.Context, proxyPort int, scheme string) string {
	// SOCKS receives the original domain name; there is no local DNS lookup
	// for the target and no direct retry outside the selected outbound.
	if scheme != "socks5h" {
		return ""
	}
	proxy := &url.URL{Scheme: scheme, Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(proxyPort))}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.com/", nil)
	if err != nil {
		return "request not created"
	}
	reply, err := client.Do(req)
	if err != nil {
		return "no HTTP response"
	}
	defer reply.Body.Close()
	return fmt.Sprintf("HTTP %d received", reply.StatusCode)
}

func checkPrivateHTTPS(t *testing.T, id int, binary string, profile Profile, routing bool, label string, includeGet bool) bool {
	t.Helper()
	return checkPrivateCore(t, id, binary, label, "http", includeGet, func(port int) obj {
		return configForMode(profile, port, routing, "proxy")
	})
}

func checkPrivateCore(t *testing.T, id int, binary, label, scheme string, includeGet bool, build func(int) obj) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	diagnostics := &liveCoreDiagnostics{categories: make(map[string]bool)}
	defer diagnostics.report(id, label)
	cmd, done, port, err := launchCoreConfig(ctx, binary, "proxy", diagnostics, build)
	if err != nil {
		diagnosticResult(id, "%s: Xray startup failed", label)
		return false
	}
	defer stopCore(cmd, done, "proxy")
	proxy := &url.URL{Scheme: scheme, Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true, TLSHandshakeTimeout: 4 * time.Second}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if scheme == "socks5h" {
		diagnosticResult(id, "%s: plain GET control: %s", label, plainHTTPThroughCore(ctx, port, scheme))
	}
	var passed bool
	methods := []string{http.MethodHead}
	if includeGet {
		methods = append(methods, http.MethodGet)
	}
	targets := []string{defaultProbeURL, backupProbeURL, "https://github.com/robots.txt"}
	if id == 1 {
		targets = append([]string{diagnosticYouTubeURL}, targets...)
	}
	for _, method := range methods {
		for i, target := range targets {
			name := "target " + strconv.Itoa(i+1)
			if target == diagnosticYouTubeURL {
				name = "YouTube"
			}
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
				diagnosticResult(id, "%s: %s %s: %d ms", label, method, name, *ms)
				passed = true
			} else {
				// httpSample also returns only a fixed category or status code.
				switch {
				case siteTLS.Load():
					detail += "; local tunnel established, site TLS started"
				case dialed.Load():
					detail += "; local socket reached, proxy handshake not completed"
				default:
					detail += "; no local socket connection"
				}
				diagnosticResult(id, "%s: %s %s: %s", label, method, name, detail)
			}
		}
	}
	return passed
}
