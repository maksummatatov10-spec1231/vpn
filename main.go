package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const stateLimit = 20 << 20

type app struct {
	token, host, dir string
	tunnel           *tunnel
	exit             chan struct{}
	mu               sync.Mutex
}

func atomicFile(path string, b []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".replace-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
func dataFile() (string, error) {
	d, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	d = filepath.Join(d, "OrbitVPN")
	return d, os.MkdirAll(d, 0700)
}
func reply(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
func fail(w http.ResponseWriter, e error) { reply(w, 400, obj{"error": e.Error()}) }
func decode(w http.ResponseWriter, r *http.Request, max int, v any) error {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, int64(max))
	d := json.NewDecoder(r.Body)
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("неверный запрос или превышен размер данных")
	}
	return nil
}
func publicIP(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, s := range []string{"100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "::/96", "64:ff9b::/96", "64:ff9b:1::/48", "2001::/32", "2002::/16"} {
		if netip.MustParsePrefix(s).Contains(a) {
			return false
		}
	}
	return true
}
func subscription(ctx context.Context, raw, userAgent string) (string, error) {
	bad := errors.New("нужна открытая HTTPS-ссылка подписки без имени пользователя и пароля")
	allowed := func(u *url.URL) bool {
		return u.Scheme == "https" && u.User == nil && validHost(u.Hostname()) && (u.Port() == "" || u.Port() == "443")
	}
	u, e := url.Parse(raw)
	if e != nil || !allowed(u) {
		return "", bad
	}
	t := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(address)
		if e != nil {
			return nil, e
		}
		ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if e != nil {
			return nil, e
		}
		d := &net.Dialer{Timeout: 4 * time.Second}
		for _, ip := range ips {
			if !publicIP(ip) {
				continue
			}
			c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if e == nil {
				return c, nil
			}
		}
		return nil, errors.New("no public endpoint")
	}}
	defer t.CloseIdleConnections()
	c := http.Client{Timeout: 15 * time.Second, Transport: t, CheckRedirect: func(r *http.Request, prev []*http.Request) error {
		if !allowed(r.URL) || len(prev) > 4 {
			return bad
		}
		return nil
	}}
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return "", bad
	}
	if strings.ContainsAny(userAgent, "\r\n") || len(userAgent) > 512 {
		return "", errors.New("некорректный User-Agent")
	}
	req.Header.Set("User-Agent", value(userAgent, "OrbitVPN/0.1"))
	req.Header.Set("Accept", "text/plain, application/json, */*")
	resp, e := c.Do(req)
	if e != nil {
		return "", errors.New("не удалось получить подписку по HTTPS")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("сервер подписки ответил HTTP %d", resp.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, importLimit+1))
	if e != nil || len(b) > importLimit {
		return "", errors.New("не удалось прочитать подписку или её размер больше 2 МБ")
	}
	return string(b), nil
}
func (a *app) api(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Orbit-Token")), []byte(a.token)) != 1 {
		http.NotFound(w, r)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+a.host {
		w.WriteHeader(403)
		return
	}
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	switch r.URL.Path {
	case "/api/load":
		a.mu.Lock()
		defer a.mu.Unlock()
		b, e := os.ReadFile(filepath.Join(a.dir, "profiles.json"))
		if os.IsNotExist(e) {
			reply(w, 200, nil)
			return
		}
		if e != nil || len(b) > stateLimit || !json.Valid(b) {
			fail(w, errors.New("не удалось прочитать локальные профили"))
			return
		}
		reply(w, 200, json.RawMessage(b))
	case "/api/save":
		var state obj
		if e := decode(w, r, stateLimit, &state); e != nil || array(state["groups"]) == nil {
			fail(w, errors.New("не удалось сохранить локальные профили: проверьте размер данных"))
			return
		}
		b, e := json.Marshal(state)
		if e == nil {
			a.mu.Lock()
			e = atomicFile(filepath.Join(a.dir, "profiles.json"), b)
			a.mu.Unlock()
		}
		if e != nil {
			fail(w, errors.New("не удалось записать локальные профили"))
			return
		}
		reply(w, 200, true)
	case "/api/import":
		var p struct {
			Text         string
			Subscription bool
			OpenVPN      bool
			UserAgent    string
		}
		if e := decode(w, r, 3*importLimit, &p); e != nil {
			fail(w, e)
			return
		}
		if p.OpenVPN {
			profile, e := parseOVPN(p.Text)
			if e != nil {
				fail(w, e)
				return
			}
			reply(w, 200, Import{Profiles: []Profile{profile}})
			return
		}
		if p.Subscription {
			t, e := subscription(r.Context(), strings.TrimSpace(p.Text), p.UserAgent)
			if e != nil {
				fail(w, e)
				return
			}
			p.Text = t
		}
		v, e := parseImport(p.Text)
		if e != nil {
			fail(w, e)
			return
		}
		reply(w, 200, v)
	case "/api/ping":
		var p struct {
			Host        string
			Port        int
			Method, URL string
			Config      obj
			Routing     bool
			Mode        string
		}
		if e := decode(w, r, importLimit, &p); e != nil || !validHost(p.Host) || p.Port < 1 || p.Port > 65535 {
			fail(w, errors.New("неверный адрес сервера"))
			return
		}
		if p.Method == "get" || p.Method == "head" {
			profile, e := fromConfig(p.Config)
			if e != nil {
				fail(w, e)
				return
			}
			ms, e := a.tunnel.proxyPing(r.Context(), profile, p.Routing, strings.ToUpper(p.Method), p.URL)
			if e != nil {
				fail(w, e)
				return
			}
			reply(w, 200, obj{"ms": ms})
			return
		}
		if p.Method == "icmp" {
			ms, e := pingICMP(r.Context(), p.Host)
			if e != nil {
				fail(w, e)
				return
			}
			reply(w, 200, obj{"ms": ms})
			return
		}
		start := time.Now()
		d := net.Dialer{Timeout: 3 * time.Second}
		c, e := d.DialContext(r.Context(), "tcp", net.JoinHostPort(p.Host, fmt.Sprint(p.Port)))
		if e != nil {
			reply(w, 200, obj{"ms": nil})
			return
		}
		c.Close()
		reply(w, 200, obj{"ms": max(1, time.Since(start).Milliseconds())})
	case "/api/status":
		reply(w, 200, a.tunnel.snapshot())
	case "/api/install":
		if e := a.tunnel.install(r.Context()); e != nil {
			fail(w, e)
			return
		}
		reply(w, 200, a.tunnel.snapshot())
	case "/api/connect":
		var p struct {
			ID      string
			Config  obj
			Routing bool
			Mode    string
		}
		if e := decode(w, r, importLimit, &p); e != nil {
			fail(w, e)
			return
		}
		if raw := str(p.Config["ovpn"]); raw != "" {
			if p.Mode != "auto" && p.Mode != "openvpn" {
				fail(w, errors.New("для этого профиля выберите Авто или OpenVPN"))
				return
			}
			profile, e := parseOVPN(raw)
			if e != nil {
				fail(w, e)
				return
			}
			if e = a.tunnel.startOpenVPN(r.Context(), p.ID, profile); e != nil {
				fail(w, e)
				return
			}
			reply(w, 200, obj{"status": a.tunnel.snapshot()})
			return
		}
		profile, e := fromConfig(p.Config)
		if e != nil {
			fail(w, e)
			return
		}
		port, e := a.tunnel.start(r.Context(), p.ID, profile, p.Routing, p.Mode)
		if e != nil {
			fail(w, e)
			return
		}
		reply(w, 200, obj{"status": a.tunnel.snapshot(), "port": port})
	case "/api/disconnect":
		if e := a.tunnel.stop(); e != nil {
			fail(w, e)
			return
		}
		reply(w, 200, a.tunnel.snapshot())
	case "/api/exit":
		if e := a.tunnel.close(); e != nil {
			fail(w, e)
			return
		}
		reply(w, 200, true)
		select {
		case a.exit <- struct{}{}:
		default:
		}
	default:
		http.NotFound(w, r)
	}
}
func (a *app) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != a.host {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		a.api(w, r)
	})
}
func run() error {
	flag.Parse()
	l, e := net.Listen("tcp4", "127.0.0.1:49273")
	if e != nil {
		return errors.New("Orbit VPN уже запущен или локальный порт занят")
	}
	defer l.Close()
	d, e := dataFile()
	if e != nil {
		return e
	}
	a := &app{dir: d, tunnel: &tunnel{dir: d}, host: l.Addr().String(), exit: make(chan struct{}, 1)}
	if e = restoreProxy(d); e != nil {
		return e
	}
	defer a.tunnel.close()
	var b [32]byte
	rand.Read(b[:])
	a.token = hex.EncodeToString(b[:])
	server := &http.Server{Handler: a.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	serve := make(chan error, 1)
	go func() { serve <- server.Serve(l) }()
	if e = json.NewEncoder(os.Stdout).Encode(obj{"url": "http://" + a.host, "token": a.token}); e != nil {
		return e
	}
	parentClosed := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(parentClosed) }()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	select {
	case <-ctx.Done():
	case <-parentClosed:
	case <-a.exit:
	case e := <-serve:
		return e
	}
	if e = a.tunnel.close(); e != nil {
		return e
	}
	c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return server.Shutdown(c)
}
func main() {
	if e := run(); e != nil {
		log.Print(e)

		os.Exit(1)
	}
}
