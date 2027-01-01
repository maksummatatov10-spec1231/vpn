package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The CI step publishes only lines emitted through this helper. Keep its
// arguments limited to our labels, numeric results, and fixed probe states.
func diagnosticResult(profile int, format string, args ...any) {
	fmt.Printf("ORBIT_DIAG_RESULT profile %d: %s\n", profile, fmt.Sprintf(format, args...))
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
			checkPrivateHTTPS(t, id, binary, p, false, "first node only (Orbit ping)", true)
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
	cmd, done, port, err := launchCore(ctx, binary, profile, routing, "proxy")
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
		for i, target := range []string{defaultProbeURL, backupProbeURL} {
			ms, detail := httpSample(ctx, client, method, target)
			if ms != nil {
				diagnosticResult(id, "%s: %s target %d: %d ms", label, method, i+1, *ms)
				passed = true
			} else {
				// httpSample also returns only a fixed category or status code.
				diagnosticResult(id, "%s: %s target %d: %s", label, method, i+1, detail)
			}
		}
	}
	return passed
}
