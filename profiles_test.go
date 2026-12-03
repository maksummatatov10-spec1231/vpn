package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "through-xray") }))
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
	cli, exit, local, e := launchCore(ctx, binary, profile, false, "proxy")
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = cli.Process.Kill(); <-exit }()
	via, _ := url.Parse("http://127.0.0.1:" + strconv.Itoa(local))
	c := http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(via)}, Timeout: 5 * time.Second}
	res, e := c.Get(httpTarget.URL)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	content, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	for _, method := range []string{"GET", "HEAD"} {
		if ms, why := httpSample(ctx, &c, method, httpTarget.URL); ms == nil {
			t.Fatalf("real Xray %s probe: %s", method, why)
		}
	}
	if string(content) != "through-xray" {
		t.Fatalf("traffic not forwarded: HTTP %d", res.StatusCode)
	}

	if os.PathSeparator == '\\' {
		tunBytes, _ := json.Marshal(configForMode(profile, local, false, "tun"))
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
