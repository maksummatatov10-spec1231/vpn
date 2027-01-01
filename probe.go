package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultProbeURL = "https://www.gstatic.com/generate_204"
const backupProbeURL = "https://cp.cloudflare.com/generate_204"
const proxyParallel = 6

var proxyPingSlots = make(chan struct{}, proxyParallel)
var directPingSlots = make(chan struct{}, 40)

type probeRequest struct {
	Host         string
	Port         int
	Method       string
	URL          string
	Config       obj
	ProfileRoute bool
	Attempts     int
}

// Samples have one entry per completed attempt. Nil means the attempt failed.
// Elapsed excludes the time waiting for a slot but includes any Xray startup.
type probeResult struct {
	Samples []*int64 `json:"samples"`
	Elapsed int64    `json:"elapsed"`
	Method  string   `json:"method"`
	Reason  string   `json:"reason,omitempty"`
	Scope   string   `json:"scope,omitempty"`
}

func (t *tunnel) probe(ctx context.Context, p probeRequest) (probeResult, error) {
	attempts := max(1, min(3, p.Attempts))
	method := p.Method
	if method == "" {
		method = "tcp"
	}
	result := probeResult{Method: method, Samples: make([]*int64, 0, attempts)}
	slots := directPingSlots
	switch method {
	case "tcp", "icmp":
		if !validHost(p.Host) || (method == "tcp" && (p.Port < 1 || p.Port > 65535)) {
			return result, errors.New("неверный адрес сервера")
		}
	case "get", "head":
		slots = proxyPingSlots
	default:
		return result, errors.New("неизвестный метод проверки")
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	start := time.Now()
	var sample func(context.Context) (*int64, string)
	closeProbe := func() {}
	switch method {
	case "tcp":
		address := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
		sample = func(ctx context.Context) (*int64, string) { return dialSample(ctx, address) }
	case "icmp":
		sample = func(ctx context.Context) (*int64, string) { return icmpSample(ctx, p.Host) }
	case "get", "head":
		if !t.installed() {
			return result, errors.New("установите Xray, чтобы проверить сервер через прокси")
		}
		targetURL := strings.TrimSpace(p.URL)
		if targetURL == "" {
			targetURL = defaultProbeURL
		}
		dst, e := url.Parse(targetURL)
		if e != nil || dst.Scheme != "https" || dst.User != nil || !validHost(dst.Hostname()) {
			return result, errors.New("укажите корректный HTTPS URL для проверки")
		}
		profile, e := fromConfig(p.Config)
		if e != nil {
			return result, e
		}
		// Full-profile checks use the same rules and fallback as Connect.
		// Single-node checks intentionally ignore any route that could bypass it.
		if p.ProfileRoute {
			result.Scope = "profile"
		}
		cmd, done, port, e := launchCore(ctx, t.binary(), profile, p.ProfileRoute, "proxy")
		if e != nil {
			return result, e
		}
		via, _ := url.Parse("http://127.0.0.1:" + strconv.Itoa(port))
		transport := &http.Transport{Proxy: http.ProxyURL(via), DisableKeepAlives: true, TLSHandshakeTimeout: 4 * time.Second, TLSClientConfig: &tls.Config{RootCAs: t.probeRoots}}
		closeProbe = func() { transport.CloseIdleConnections(); stopCore(cmd, done, "proxy") }
		client := &http.Client{Transport: transport, Timeout: 4800 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		target := dst.String()
		mayFallback := target == defaultProbeURL
		sample = func(ctx context.Context) (*int64, string) {
			ms, reason := httpSample(ctx, client, strings.ToUpper(method), target)
			if ms == nil && mayFallback && ctx.Err() == nil {
				mayFallback = false
				alt, why := httpSample(ctx, client, strings.ToUpper(method), backupProbeURL)
				if alt != nil {
					target = backupProbeURL
					return alt, ""
				}
				reason = reason + " · резервный URL: " + why
			}
			return ms, reason
		}
	}
	defer closeProbe()
	for range attempts {
		if ctx.Err() != nil {
			break
		}
		ms, why := sample(ctx)
		result.Samples = append(result.Samples, ms)
		if why != "" {
			result.Reason = why
		}
	}
	result.Elapsed = max(1, time.Since(start).Milliseconds())
	return result, nil
}
func dialSample(ctx context.Context, address string) (*int64, string) {
	start := time.Now()
	d := net.Dialer{Timeout: 2400 * time.Millisecond}
	conn, e := d.DialContext(ctx, "tcp", address)
	if e != nil {
		var dns *net.DNSError
		var ne net.Error
		switch {
		case errors.As(e, &dns) && dns.IsNotFound:
			return nil, "DNS: имя не найдено"
		case errors.As(e, &ne) && ne.Timeout():
			return nil, "TCP: тайм-аут"
		default:
			return nil, "TCP: порт не ответил"
		}
	}
	_ = conn.Close()
	ms := max(1, time.Since(start).Milliseconds())
	return &ms, ""
}
func httpSample(ctx context.Context, c *http.Client, method, target string) (*int64, string) {
	req, e := http.NewRequestWithContext(ctx, method, target, nil)
	if e != nil {
		return nil, "некорректный URL"
	}
	req.Header.Set("User-Agent", "OrbitVPN/0.2")
	start := time.Now()
	resp, e := c.Do(req)
	if e != nil {
		var ne net.Error
		var badCert *tls.CertificateVerificationError
		var unknownCA x509.UnknownAuthorityError
		var rejected x509.CertificateInvalidError
		switch {
		case errors.As(e, &badCert), errors.As(e, &unknownCA), errors.As(e, &rejected):
			return nil, "Proxy: не прошла проверка TLS-сертификата тестового сайта"
		case errors.As(e, &ne) && ne.Timeout():
			return nil, "Proxy: тайм-аут HTTPS"
		case errors.Is(e, io.EOF), errors.Is(e, io.ErrUnexpectedEOF), errors.Is(e, io.ErrClosedPipe):
			return nil, "Proxy: соединение закрыто до ответа HTTPS"
		}
		return nil, "Proxy: Xray не получил ответ по HTTPS"
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return nil, fmt.Sprintf("Тестовый сайт: HTTP %d", resp.StatusCode)
	}
	ms := max(1, time.Since(start).Milliseconds())
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	return &ms, ""
}
func icmpSample(ctx context.Context, host string) (*int64, string) {
	ms, err := pingICMP(ctx, host)
	if err != nil {
		return nil, err.Error()
	}
	if ms == nil {
		return nil, "ICMP: нет ответа"
	}
	return ms, ""
}
