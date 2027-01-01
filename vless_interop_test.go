package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"
)

// Verify the same authenticated transport family as AutoSelect's WebSocket
// node against our own loopback Xray server. No real profile or credentials
// participate, and the server may only forward to the loopback HTTPS fixture.
func TestVLESSWebSocketHTTPSInterop(t *testing.T) {
	binary := os.Getenv("ORBIT_INTEROP_CORE")
	if binary == "" {
		t.Skip("official Xray test binary not supplied")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	const host = "relay.example.test"
	const fixtureID = "09956ab7-c2f9-4c33-9092-c4f18564efc5"
	const body = "orbit-vless-fixture"
	certificate, key := makeRelayCertificate(t, host)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fixture" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	defer origin.Close()
	originPort := origin.Listener.Addr().(*net.TCPAddr).Port
	stream := func(tls obj) obj {
		return obj{"security": "tls", "network": "ws", "tlsSettings": tls, "wsSettings": obj{"path": "/fixture-ws"}}
	}
	var relayLog bytes.Buffer
	relay, relayDone, relayPort, err := launchCoreConfig(ctx, binary, "proxy", &relayLog, func(port int) obj {
		return obj{
			"log": obj{"loglevel": "none"},
			"inbounds": []any{obj{"listen": "127.0.0.1", "port": port, "protocol": "vless",
				"settings":       obj{"decryption": "none", "clients": []any{obj{"id": fixtureID}}},
				"streamSettings": stream(obj{"certificates": []any{obj{"certificate": []string{certificate}, "key": []string{key}}}}),
			}},
			// Freedom denies private targets by default on a VLESS inbound.
			// This disposable server allows exactly the test origin and port.
			"outbounds": []any{obj{"protocol": "blackhole"}, obj{"protocol": "freedom", "tag": "fixture-only", "settings": obj{
				"finalRules": []any{
					obj{"action": "allow", "network": "tcp", "ip": []string{"127.0.0.1/32"}, "port": strconv.Itoa(originPort)},
					obj{"action": "block"},
				},
			}}},
			"routing": obj{"rules": []any{obj{"type": "field", "network": "tcp", "ip": []string{"127.0.0.1/32"}, "port": strconv.Itoa(originPort), "outboundTag": "fixture-only"}}},
		}
	})
	if err != nil {
		t.Fatalf("local VLESS relay did not start: %s\n%s", err, relayLog.String())
	}
	defer func() {
		stopCore(relay, relayDone, "proxy")
		if t.Failed() {
			t.Logf("Synthetic relay log: %s", relayLog.String())
		}
	}()

	for _, tc := range []struct {
		name, identity string
		wantPage       bool
	}{{"authenticated", host, true}, {"wrong identity", "wrong.example.test", false}} {
		t.Run(tc.name, func(t *testing.T) {
			profile, err := fromConfig(obj{"outbounds": []any{obj{"protocol": "vless",
				"settings": obj{"vnext": []any{obj{"address": "127.0.0.1", "port": relayPort,
					"users": []any{obj{"id": fixtureID, "encryption": "none"}},
				}}},
				"streamSettings": stream(obj{"serverName": tc.identity, "fingerprint": "safari",
					"certificates": []any{obj{"certificate": []string{certificate}, "usage": "verify"}},
				}),
			}}})
			if err != nil {
				t.Fatal("Orbit did not import the standard VLESS profile")
			}
			var clientLog bytes.Buffer
			cmd, done, port, err := launchCoreWithDiagnostics(ctx, binary, profile, false, "proxy", &clientLog)
			if err != nil {
				t.Fatalf("Orbit did not launch the synthetic VLESS profile: %s\n%s", err, clientLog.String())
			}
			defer func() {
				stopCore(cmd, done, "proxy")
				if t.Failed() {
					t.Logf("Synthetic client log: %s", clientLog.String())
				}
			}()
			transport := origin.Client().Transport.(*http.Transport).Clone()
			transport.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))})
			defer transport.CloseIdleConnections()
			client := &http.Client{Transport: transport, Timeout: 6 * time.Second}
			if sample, reason := httpSample(ctx, client, http.MethodHead, origin.URL+"/fixture"); (sample != nil) != tc.wantPage {
				t.Fatalf("unexpected HTTPS HEAD result: %s", reason)
			}
			if !tc.wantPage {
				return
			}
			resp, err := client.Get(origin.URL + "/fixture")
			if err != nil {
				t.Fatal("HTTPS GET through the relay failed")
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
			if err != nil || resp.StatusCode != http.StatusOK || string(b) != body {
				t.Fatal("relay did not return the expected HTTPS page")
			}
		})
	}
}

func makeRelayCertificate(t *testing.T, host string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal("could not generate fixture key")
	}
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{host},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal("could not generate fixture certificate")
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal("could not encode fixture key")
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}))
}
