package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testID = "11111111-2222-4333-8444-555555555555"

func TestImport(t *testing.T) {
	text := "#profile-title: example\n" + "vless://" + testID + "@example.test:443?type=ws&security=tls&path=%2Fweb#Example\n" + "vmess://" + base64.RawStdEncoding.EncodeToString([]byte(`{"ps":"VMess","add":"example.test","port":"443","id":"`+testID+`","net":"tcp"}`)) + "\nss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:not-a-real-key")) + "@example.test:8388#SS\ntrojan://sample@example.test:443#Trojan\nhy2://dummy@example.test:443#Hy2\nnot-supported"
	result, err := parseImport(text)
	if err != nil || len(result.Profiles) != 5 || result.Skipped != 1 {
		t.Fatalf("profiles=%d skipped=%d err=%v", len(result.Profiles), result.Skipped, err)
	}
	if result.Profiles[0].Name != "Example" || result.Profiles[0].Network != "ws" {
		t.Fatal("URI fields lost")
	}
	enc := base64.StdEncoding.EncodeToString([]byte(text))
	result, err = parseImport(enc)
	if err != nil || len(result.Profiles) != 5 {
		t.Fatal("base64 subscription failed")
	}
}
func TestImportJSONRestrictsInbounds(t *testing.T) {
	raw := `[{"remarks":"Example","api":{},"inbounds":[{"listen":"0.0.0.0"}],"routing":{"rules":[]},"outbounds":[{"protocol":"vless","tag":"proxy","settings":{"address":"example.test","port":443,"id":"` + testID + `","encryption":"none"}},{"protocol":"blackhole","tag":"block"}]}]`
	r, e := parseImport(raw)
	if e != nil || len(r.Profiles) != 1 {
		t.Fatalf("parse: %v", e)
	}
	p := r.Profiles[0]
	if p.Config["inbounds"] != nil || p.Config["api"] != nil {
		t.Fatal("untrusted listener/API persisted")
	}
	cfg := runtimeConfig(p, 12345, false)
	if len(array(cfg["outbounds"])) != 1 || cfg["routing"] != nil || object(array(cfg["inbounds"])[0])["listen"] != "127.0.0.1" {
		t.Fatal("unsafe output or wrong routing")
	}
	if count := len(array(configForMode(p, 12345, true, "tun")["inbounds"])); count != 2 {
		t.Fatalf("expected TUN inlet, got %d", count)
	}
	_, e = parseImport(strings.Replace(raw, `"api":{}`, `"dns":{"servers":["ext:example.dat:test"]}`, 1))
	if e == nil {
		t.Fatal("unexpected external asset reference")
	}
}
func TestAuth(t *testing.T) {
	a := &app{token: "example-token", host: "127.0.0.1:49273", dir: t.TempDir(), tunnel: &tunnel{dir: t.TempDir()}}
	for _, c := range []struct {
		host, token, origin string
		code                int
	}{{"example.test", "", "", 403}, {a.host, "", "", 404}, {a.host, a.token, "https://example.test", 403}, {a.host, a.token, "", 200}} {
		r := httptest.NewRequest(http.MethodPost, "http://"+c.host+"/api/status", nil)
		r.Header.Set("X-Orbit-Token", c.token)
		r.Header.Set("Origin", c.origin)
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		if w.Code != c.code {
			t.Fatalf("got %d want %d", w.Code, c.code)
		}
	}
}
func TestXrayLoopback(t *testing.T) {
	binary := os.Getenv("ORBIT_TEST_XRAY")
	if binary == "" {
		t.Skip("set ORBIT_TEST_XRAY to an official Xray executable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	httpTarget := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "through-xray") }))
	defer httpTarget.Close()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	// Xray blocks private destinations by default on VLESS servers. Make a
	// narrowly scoped exception for just the synthetic test endpoint.
	dest, _ := url.Parse(httpTarget.URL)
	serverConfig := obj{"log": obj{"loglevel": "none"}, "inbounds": []any{obj{"listen": "127.0.0.1", "port": port, "protocol": "vless", "settings": obj{"decryption": "none", "clients": []any{obj{"id": testID}}}}}, "outbounds": []any{obj{"protocol": "freedom", "settings": obj{"finalRules": []any{obj{"action": "allow", "network": "tcp", "port": dest.Port(), "ip": []string{"127.0.0.1/32"}}}}}}}
	b, _ := json.Marshal(serverConfig)
	srv := exec.CommandContext(ctx, binary, "run", "-c", "stdin:")
	srv.Dir = filepath.Dir(binary)
	srv.Stdin = strings.NewReader(string(b))
	if e = srv.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { _ = srv.Process.Kill(); _ = srv.Wait() }()
	for i := 0; i < 70; i++ {
		c, e := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(port), 100*time.Millisecond)
		if e == nil {
			c.Close()
			break
		}
		time.Sleep(45 * time.Millisecond)
	}
	profile, e := parseLink("vless://" + testID + "@127.0.0.1:" + strconv.Itoa(port))
	if e != nil {
		t.Fatal(e)
	}
	// Exercise the same authenticated endpoint that the Flutter Windows app calls,
	// with a local HTTPS origin trusted only in this test.
	dir := t.TempDir()
	roots := x509.NewCertPool()
	roots.AddCert(httpTarget.Certificate())
	engine := &tunnel{dir: dir, probeRoots: roots}
	binaryBytes, e := os.ReadFile(binary)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(filepath.Dir(engine.binary()), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(engine.binary(), binaryBytes, 0700); e != nil {
		t.Fatal(e)
	}
	a := &app{token: "synthetic-probe-token", host: "127.0.0.1:49273", tunnel: engine}
	// Even an explicit group block rule cannot intercept this selected-outbound probe.
	profile.Config["outbounds"] = append(array(profile.Config["outbounds"]), obj{"protocol": "blackhole", "tag": "block"})
	profile.Config["routing"] = obj{"rules": []any{obj{"type": "field", "network": "tcp", "outboundTag": "block"}}}
	for _, method := range []string{"get", "head"} {
		body, _ := json.Marshal(probeRequest{Config: profile.Config, Method: method, URL: httpTarget.URL, Attempts: 3})
		r := httptest.NewRequest(http.MethodPost, "http://"+a.host+"/api/ping", strings.NewReader(string(body))).WithContext(ctx)
		r.Header.Set("X-Orbit-Token", a.token)
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		var got probeResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Samples) != 3 || got.Method != method || got.Elapsed < 1 {
			t.Fatalf("Xray API %s: HTTP %d %s", method, w.Code, w.Body)
		}
		for _, sample := range got.Samples {
			if sample == nil || *sample < 1 {
				t.Fatalf("Xray API %s: %s", method, w.Body)
			}
		}
	}

	// Force the main balancer to have no candidates, then use Xray's internal
	// fallback dispatch to reach the backup via the real HTTP proxy listener.
	fixture, err := os.ReadFile("testdata/loopback_failover.json")
	if err != nil {
		t.Fatal(err)
	}
	bound := strings.NewReplacer(`"address":"main.example.test","port":443`, `"address":"127.0.0.1","port":1`, `"address":"backup.example.test","port":443`, `"address":"127.0.0.1","port":`+strconv.Itoa(port), "11111111-2222-4333-8444-555555555555", testID, `"selector":["main-"]`, `"selector":["no-match-"]`).Replace(string(fixture))
	parsed, err := parseImport(bound)
	if err != nil {
		t.Fatal(err)
	}
	testConfig, _ := json.Marshal(configForMode(parsed.Profiles[0], 21980, true, "proxy"))
	checkFallback := exec.CommandContext(ctx, binary, "run", "-test", "-c", "stdin:")
	checkFallback.Stdin = bytes.NewReader(testConfig)
	checkFallback.Dir = filepath.Dir(binary)
	if diagnostics, err := checkFallback.CombinedOutput(); err != nil {
		t.Fatalf("synthetic failover config: %v %s", err, diagnostics)
	}
	cmd, exited, proxyPort, err := launchCore(ctx, binary, parsed.Profiles[0], true, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); <-exited }()
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(proxyPort))}
	tr := &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{RootCAs: roots}}
	defer tr.CloseIdleConnections()
	res, err := (&http.Client{Transport: tr, Timeout: 3 * time.Second}).Get(httpTarget.URL)
	if err != nil {
		t.Fatalf("fallback HTTPS: %v", err)
	}
	defer res.Body.Close()
	bodyBytes, err := io.ReadAll(res.Body)
	if err != nil || string(bodyBytes) != "through-xray" {
		t.Fatalf("fallback response: %d %v", res.StatusCode, err)
	}

	for _, ruled := range []bool{false, true} {
		p := probeRequest{Config: parsed.Profiles[0].Config, Method: "head", URL: httpTarget.URL, Attempts: 2, ProfileRoute: ruled}
		result, err := engine.probe(ctx, p)
		if err != nil || len(result.Samples) != 2 {
			t.Fatalf("fallback probe: %+v %v", result, err)
		}
		if (result.Scope == "profile") != ruled {
			t.Fatalf("wrong probe scope: %+v", result)
		}
		for _, sample := range result.Samples {
			if (sample != nil) != ruled {
				t.Fatalf("only the routed probe should reach backup: %+v", result)
			}
		}
	}

	if os.PathSeparator == '\\' {
		tunBytes, _ := json.Marshal(configForMode(profile, port, false, "tun"))
		check := exec.CommandContext(ctx, binary, "run", "-test", "-c", "stdin:")
		check.Stdin = strings.NewReader(string(tunBytes))
		check.Dir = filepath.Dir(binary)
		if out, e := check.CombinedOutput(); e != nil {
			t.Fatalf("TUN config validation: %v %s", e, out)
		}
	}
}

func TestOpenVPNSafeImport(t *testing.T) {
	raw := `client
 dev tun
 proto tcp-client
 remote example.test 443
 <ca>
 TESTONLY
 </ca>
 <cert>
 TESTONLY
 </cert>
 <key>
 TESTONLY
 </key>
 `
	p, e := parseOVPN(raw)
	if e != nil || p.Protocol != "openvpn" || p.Host != "example.test" || p.Port != 443 {
		t.Fatalf("failed to import inline profile: %v", e)
	}
	if !strings.Contains(str(p.Config["ovpn"]), "remote-cert-tls server") {
		t.Fatal("missing server certificate check")
	}
	if _, e = parseOVPN(str(p.Config["ovpn"])); e != nil {
		t.Fatal("could not reopen imported profile")
	}
	for _, unsafe := range []string{"script-security 2", "up cmd.exe", "auth-user-pass secret.txt", "plugin driver.dll", "management 127.0.0.1 5555", "ca /tmp/cert.pem"} {
		if _, e = parseOVPN(raw + unsafe); e == nil {
			t.Fatal("accepted unsafe profile directive")
		}
	}
}

func TestBalancedProfileRouting(t *testing.T) {
	fixture, err := os.ReadFile("testdata/balanced_profile.json")
	if err != nil {
		t.Fatal(err)
	}
	result, err := parseImport(string(fixture))
	if err != nil || len(result.Profiles) != 1 {
		t.Fatalf("expected one compound profile: %v", err)
	}
	encoded, err := json.Marshal(result.Profiles[0].Config)
	if err != nil {
		t.Fatal(err)
	}
	var saved obj
	if err = json.Unmarshal(encoded, &saved); err != nil {
		t.Fatal(err)
	}
	p, err := fromConfig(saved)
	if err != nil {
		t.Fatal(err)
	}
	if p.Config["inbounds"] != nil {
		t.Fatal("imported listeners must not survive")
	}
	check := func(c obj, want string) {
		t.Helper()
		if c["orbitInboundTags"] != nil || len(array(c["outbounds"])) != 3 || c["burstObservatory"] == nil {
			t.Fatal("incorrect runtime projection")
		}
		routing := object(c["routing"])
		rules := array(routing["rules"])
		if len(array(routing["balancers"])) != 1 || str(object(rules[2])["balancerTag"]) != "best" {
			t.Fatal("balancer lost")
		}
		if got := fmt.Sprint(object(rules[0])["inboundTag"]); got != want {
			t.Fatalf("inbound mapping: %s", got)
		}
		if got := fmt.Sprint(object(rules[1])["inboundTag"]); got != "[dns-internal dns-upstream]" {
			t.Fatal("internal DNS rules modified")
		}
	}
	proxy := configForMode(p, 21980, true, "proxy")
	check(proxy, "[http]")
	check(configForMode(p, 21980, true, "tun"), "[http tun]")
	check(proxy, "[http]")
	direct := configForMode(p, 21980, false, "proxy")
	if direct["routing"] != nil || len(array(direct["outbounds"])) != 1 {
		t.Fatal("routing-off behavior changed")
	}
	if binary := os.Getenv("ORBIT_TEST_XRAY"); binary != "" {
		b, _ := json.Marshal(proxy)
		cmd := exec.CommandContext(t.Context(), binary, "run", "-test", "-c", "stdin:")
		cmd.Stdin = strings.NewReader(string(b))
		cmd.Dir = filepath.Dir(binary)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("core rejected synthetic balanced profile: %v %s", err, out)
		}
	}
}

func TestLoopbackFailoverImport(t *testing.T) {
	fixture, err := os.ReadFile("testdata/loopback_failover.json")
	if err != nil {
		t.Fatal(err)
	}
	imported, err := parseImport(string(fixture))
	if err != nil || len(imported.Profiles) != 1 {
		t.Fatalf("import: %v", err)
	}
	stored, err := fromConfig(imported.Profiles[0].Config)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"proxy", "tun"} {
		cfg := configForMode(stored, 21980, true, mode)
		rules := array(object(cfg["routing"])["rules"])
		if len(array(cfg["outbounds"])) != 3 || fmt.Sprint(object(rules[0])["inboundTag"]) != "[backup-internal]" || !slices.Contains(array(object(rules[1])["inboundTag"]), any("http")) {
			t.Fatal("lost fallback or inbound mapping")
		}
	}
	if len(array(configForMode(stored, 21980, false, "proxy")["outbounds"])) != 1 {
		t.Fatal("fallback leaked into single-node mode")
	}
	for _, tc := range []struct{ old, new string }{
		{`"fallbackTag":"backup-node"`, `"fallbackTag":"fallback-dispatch"`},
		{`"selector":["backup-"]`, `"selector":["fallback-"]`},
		{`"inboundTag":"backup-internal"`, `"inboundTag":"http"`},
		{`"inboundTag":["backup-internal"]`, `"inboundTag":["backup-internal"],"network":"tcp"`},
		{`"fallbackTag":"backup-node"`, `"FallbackTag":"fallback-dispatch","fallbackTag":"backup-node"`},
		{`"protocol":"vless","tag":"backup-node"`, `"protocol":"vless","tag":"backup-node","proxySettings":{"tag":"fallback-dispatch"}`},
	} {
		bad := strings.Replace(string(fixture), tc.old, tc.new, 1)
		if bad == string(fixture) {
			t.Fatalf("broken test: %s", tc.old)
		}
		if _, err := parseImport(bad); err == nil {
			t.Fatalf("accepted unsafe fallback: %s", tc.new)
		}
	}
}
