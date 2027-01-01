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
		if raw == "" {
			t.Errorf("profile %d: secret missing; no network check performed", i+1)
		}
	}
	if t.Failed() {
		return
	}
	for i, raw := range configs {
		t.Run(strconv.Itoa(i+1), func(t *testing.T) {
			result, err := parseImport(raw)
			if err != nil || len(result.Profiles) != 1 {
				t.Fatal("expected exactly one supported Xray profile")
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
					t.Logf("node %d TCP: %d ms", count, *ms)
				} else {
					// dialSample returns fixed text, not the original error.
					t.Logf("node %d TCP: %s", count, detail)
				}
			}
			if !checkPrivateHTTPS(t, binary, p, true) {
				t.Error("no HTTPS response with profile routing enabled")
			}
			checkPrivateHTTPS(t, binary, p, false)
		})
	}
}

func checkPrivateHTTPS(t *testing.T, binary string, profile Profile, routing bool) bool {
	t.Helper()
	label := "first node only (Orbit ping)"
	if routing {
		label = "full routing (can choose direct or balanced routes)"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd, done, port, err := launchCore(ctx, binary, profile, routing, "proxy")
	if err != nil {
		t.Logf("%s: Xray startup failed", label)
		return false
	}
	defer stopCore(cmd, done, "proxy")
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true, TLSHandshakeTimeout: 4 * time.Second}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var passed bool
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		for i, target := range []string{defaultProbeURL, backupProbeURL} {
			ms, detail := httpSample(ctx, client, method, target)
			if ms != nil {
				t.Logf("%s: %s target %d: %d ms", label, method, i+1, *ms)
				passed = true
			} else {
				// httpSample also returns only a fixed category or status code.
				t.Logf("%s: %s target %d: %s", label, method, i+1, detail)
			}
		}
	}
	return passed
}
