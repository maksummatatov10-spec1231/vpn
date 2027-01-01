package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"
)

const coreVersion = "v26.11.9"
const releaseURL = "https://github.com/XTLS/Xray-core/releases/download/" + coreVersion + "/"

type tunnel struct {
	probeRoots    *x509.CertPool // nil uses the platform trust store
	graceful      func()
	mu            sync.Mutex
	dir           string
	proc          *exec.Cmd
	done          chan struct{}
	connected     time.Time
	active        string
	mode          string
	status        string
	installing    bool
	closing       bool
	cancelInstall context.CancelFunc
}

func (t *tunnel) binary() string {
	s := "xray"
	if runtime.GOOS == "windows" {
		s += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		bundled := filepath.Join(filepath.Dir(exe), "xray", s)
		if st, e := os.Stat(bundled); e == nil && st.Mode().IsRegular() {
			return bundled
		}
	}
	return filepath.Join(t.dir, "core-"+coreVersion, s)
}
func (t *tunnel) installed() bool {
	s, e := os.Stat(t.binary())
	return e == nil && s.Mode().IsRegular()
}
func (t *tunnel) snapshot() obj {
	t.mu.Lock()
	defer t.mu.Unlock()
	return obj{"installed": t.installed(), "installing": t.installing, "active": t.active, "mode": t.mode, "since": t.connected.UnixMilli(), "message": t.status, "version": coreVersion, "systemProxy": runtime.GOOS == "windows"}
}
func (t *tunnel) install(ctx context.Context) error {
	t.mu.Lock()
	if t.closing || t.installing || t.proc != nil {
		t.mu.Unlock()
		return errors.New("ядро занято")
	}
	if t.installed() {
		t.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	t.cancelInstall = cancel
	t.installing = true
	t.mu.Unlock()
	defer func() { cancel(); t.mu.Lock(); t.installing = false; t.cancelInstall = nil; t.mu.Unlock() }()
	if runtime.GOARCH != "amd64" {
		return errors.New("автоустановка доступна для x64")
	}
	var sum string
	switch runtime.GOOS {
	case "windows":
		sum = "1262522266337b824f07beb8e1375786b437683b3890105469088f8e17e0a69d"
	case "linux":
		sum = "b651f7e1d9966ee2c1b1ee1bf8b52c72771824d3065dce96bbc8bcc19ed95f82"
	default:
		return errors.New("автоустановка не поддерживается на этой системе")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", releaseURL+"Xray-"+runtime.GOOS+"-64.zip", nil)
	resp, err := (&http.Client{CheckRedirect: func(r *http.Request, prev []*http.Request) error {
		h := r.URL.Hostname()
		if len(prev) > 4 || r.URL.Scheme != "https" || (h != "github.com" && h != "release-assets.githubusercontent.com" && h != "objects.githubusercontent.com") {
			return errors.New("untrusted redirect")
		}
		return nil
	}}).Do(req)
	downloadErr := errors.New("не удалось скачать Xray с GitHub: проверьте доступ к GitHub и повторите")
	if err != nil {
		return downloadErr
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return downloadErr
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 35<<20))
	if err != nil {
		return downloadErr
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != sum {
		return errors.New("контрольная сумма Xray не совпала")
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return errors.New("неверный архив Xray")
	}
	temp, err := os.MkdirTemp(t.dir, "core-stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	found := false
	for _, f := range z.File {
		switch f.Name {
		case filepath.Base(t.binary()), "geoip.dat", "geosite.dat", "LICENSE", "README.md", "wintun.dll":
		default:
			continue
		}
		if !f.Mode().IsRegular() || f.UncompressedSize64 > 100<<20 {
			return errors.New("неверный файл в архиве")
		}
		r, e := f.Open()
		if e != nil {
			return e
		}
		w, e := os.OpenFile(filepath.Join(temp, f.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if e != nil {
			r.Close()
			return e
		}
		_, e = io.Copy(w, io.LimitReader(r, 100<<20))
		ce := w.Close()
		r.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
		if f.Name == filepath.Base(t.binary()) {
			found = true
		}
	}
	if !found {
		return errors.New("ядро не найдено в архиве")
	}
	return os.Rename(temp, filepath.Dir(t.binary()))
}
func (t *tunnel) stop() error {
	t.mu.Lock()
	if t.proc == nil {
		defer t.mu.Unlock()
		return restoreProxy(t.dir)
	}
	c, done, graceful := t.proc, t.done, t.graceful
	t.mu.Unlock()
	if graceful != nil {
		graceful()
		select {
		case <-done:
			return nil
		case <-time.After(3 * time.Second):
		}
	}
	_ = c.Process.Kill()
	<-done
	return nil
}
func (t *tunnel) close() error {
	t.mu.Lock()
	t.closing = true
	if t.cancelInstall != nil {
		t.cancelInstall()
	}
	t.mu.Unlock()
	return t.stop()
}
func runtimeConfig(p Profile, port int, routing bool) obj {
	c := obj{}
	for k, v := range p.Config {
		if k != "orbitInboundTags" {
			c[k] = v
		}
	}
	if !routing {
		delete(c, "routing")
		delete(c, "observatory")
		delete(c, "burstObservatory")
		delete(c, "dns")
		c["outbounds"] = array(c["outbounds"])[:1]
	}
	c["log"] = obj{"loglevel": "none"}
	c["inbounds"] = []any{obj{"tag": "http", "listen": "127.0.0.1", "port": port, "protocol": "http", "settings": obj{}, "sniffing": obj{"enabled": true, "routeOnly": true, "destOverride": []string{"http", "tls", "quic"}}}}
	return c
}
func configForMode(p Profile, port int, routing bool, mode string) obj {
	c := runtimeConfig(p, port, routing)
	capture := []string{"http"}
	if mode == "tun" {
		capture = append(capture, "tun")
	}
	if routing {
		rebindImportedRules(c, array(p.Config["orbitInboundTags"]), capture)
	}
	if mode == "tun" {
		c["inbounds"] = append(array(c["inbounds"]), obj{"tag": "tun", "protocol": "tun", "settings": obj{
			"name": "Orbit VPN", "mtu": 1500, "gateway": []string{"172.30.238.1/30", "fd57:72b5:13f2::1/126"},
			"dns": []string{"1.1.1.1", "2606:4700:4700::1111"}, "autoSystemRoutingTable": []string{"0.0.0.0/0", "::/0"},
			"autoOutboundsInterface": "auto", "autoSystemWfpBlockLeak": []string{"53", "853", "windnsclient"},
		}, "sniffing": obj{"enabled": true, "routeOnly": true, "destOverride": []string{"http", "tls", "quic"}}})
	}
	return c
}

// Keep DNS-generated traffic rules intact and replace only references to
// discarded client listeners. Preserve rule order and balancer selectors.
func rebindImportedRules(config obj, tags []any, capture []string) {
	routing := object(config["routing"])
	oldRules := array(routing["rules"])
	if len(tags) == 0 || len(oldRules) == 0 {
		return
	}
	aliases := map[string]bool{}
	for _, raw := range tags {
		aliases[str(raw)] = true
	}
	dns := object(config["dns"])
	delete(aliases, str(dns["tag"]))
	for _, raw := range array(dns["servers"]) {
		delete(aliases, str(object(raw)["tag"]))
	}
	copyObject := func(m obj) obj {
		n := obj{}
		for k, v := range m {
			n[k] = v
		}
		return n
	}
	rules := make([]any, 0, len(oldRules))
	for _, raw := range oldRules {
		rule := object(raw)
		replace := false
		for _, tag := range array(rule["inboundTag"]) {
			replace = replace || aliases[str(tag)]
		}
		if !replace {
			rules = append(rules, raw)
			continue
		}
		seen := map[string]bool{}
		tags := []any{}
		add := func(tag string) {
			if tag != "" && !seen[tag] {
				seen[tag] = true
				tags = append(tags, tag)
			}
		}
		for _, tag := range array(rule["inboundTag"]) {
			if !aliases[str(tag)] {
				add(str(tag))
			}
		}
		for _, tag := range capture {
			add(tag)
		}
		next := copyObject(rule)
		next["inboundTag"] = tags
		rules = append(rules, next)
	}
	updated := copyObject(routing)
	updated["rules"] = rules
	config["routing"] = updated
}

func launchCore(ctx context.Context, binary string, p Profile, routing bool, mode string) (*exec.Cmd, chan error, int, error) {
	return launchCoreWithDiagnostics(ctx, binary, p, routing, mode, nil)
}

// The optional diagnostic sink must classify errors without publishing raw core logs.
func launchCoreWithDiagnostics(ctx context.Context, binary string, p Profile, routing bool, mode string, diagnostics io.Writer) (*exec.Cmd, chan error, int, error) {
	return launchCoreConfig(ctx, binary, mode, diagnostics, func(port int) obj {
		return configForMode(p, port, routing, mode)
	})
}

func launchCoreConfig(ctx context.Context, binary, mode string, diagnostics io.Writer, build func(int) obj) (*exec.Cmd, chan error, int, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, 0, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	config := build(port)
	if diagnostics != nil {
		config["log"] = obj{"loglevel": "info", "access": "none"}
	}
	b, err := json.Marshal(config)
	if err != nil {
		return nil, nil, 0, err
	}
	cmd := exec.Command(binary, "run", "-c", "stdin:")
	cmd.Stdin = bytes.NewReader(b)
	cmd.Stdout, cmd.Stderr = diagnostics, diagnostics
	cmd.Dir = filepath.Dir(binary)
	cmd.Env = append(os.Environ(), "XRAY_LOCATION_ASSET="+cmd.Dir)
	prepareChild(cmd)
	if mode == "tun" {
		if err := prepareTun(cmd); err != nil {
			return nil, nil, 0, err
		}
	}
	// Do not surface core errors containing profile secrets.
	if err = cmd.Start(); err != nil {
		return nil, nil, 0, errors.New("не удалось запустить Xray")
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	abort := func() { stopCore(cmd, exited, mode) }
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	ready := false
	for !ready {
		select {
		case <-ctx.Done():
			abort()
			return nil, nil, 0, errors.New("подключение отменено")
		case <-deadline.C:
			abort()
			return nil, nil, 0, errors.New("Xray не открыл локальный прокси")
		case <-exited:
			return nil, nil, 0, errors.New("Xray отклонил конфигурацию. Проверьте исходный профиль, DNS и правила")
		case <-tick.C:
			c, e := net.DialTimeout("tcp4", addr, 50*time.Millisecond)
			if e == nil {
				c.Close()
				ready = true
			}
		}
	}

	return cmd, exited, port, nil
}
func (t *tunnel) start(ctx context.Context, id string, p Profile, routing bool, mode string) (int, error) {
	if id == "" {
		return 0, errors.New("выберите сервер")
	}
	if mode == "auto" || mode == "" {
		mode = "proxy"
	}
	if mode != "proxy" && mode != "tun" {
		return 0, errors.New("неподдерживаемый режим подключения")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closing || t.installing || t.proc != nil {
		return 0, errors.New("сначала отключите текущее соединение")
	}
	if !t.installed() {
		return 0, errors.New("сначала установите ядро Xray")
	}
	if mode == "tun" {
		if e := checkTun(t.binary()); e != nil {
			return 0, e
		}
	}
	if e := restoreProxy(t.dir); e != nil {
		return 0, e
	}
	cmd, exited, port, err := launchCore(ctx, t.binary(), p, routing, mode)
	if err != nil {
		return 0, err
	}
	abort := func() { stopCore(cmd, exited, mode) }
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if mode == "tun" {
		if e := waitTun(ctx, exited); e != nil {
			if !errors.Is(e, errCoreExited) {
				abort()
			}
			return 0, e
		}
	}
	if mode == "proxy" {
		if err := enableProxy(t.dir, addr); err != nil {
			abort()
			_ = restoreProxy(t.dir)
			return 0, err
		}
	}
	t.proc = cmd
	t.done = make(chan struct{})
	t.connected = time.Now()
	t.active = id
	t.mode = mode
	if mode == "tun" {
		t.graceful = func() { requestTunStop(cmd) }
	}
	t.status = ""
	go func() {
		e := <-exited
		t.mu.Lock()
		defer t.mu.Unlock()
		t.proc = nil
		t.active = ""
		t.mode = ""
		t.graceful = nil
		t.connected = time.Time{}
		if e != nil && !wasKilled(e) {
			t.status = "ядро остановилось"
		}
		if e := restoreProxy(t.dir); e != nil {
			t.status = e.Error()
		}
		close(t.done)
	}()
	return port, nil
}

var errCoreExited = errors.New("Xray остановился при создании TUN: проверьте Wintun и права администратора")

func waitTun(ctx context.Context, exited <-chan error) error {
	deadline := time.NewTimer(7 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-exited:
			return errCoreExited
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("адаптер Orbit VPN не перешёл в активное состояние")
		case <-tick.C:
			if dev, e := net.InterfaceByName("Orbit VPN"); e == nil && dev.Flags&net.FlagUp != 0 {
				addrs, _ := dev.Addrs()
				for _, a := range addrs {
					if a.String() == "172.30.238.1/30" {
						return nil
					}
				}
			}
		}
	}
}

func stopCore(cmd *exec.Cmd, exited <-chan error, mode string) {
	if mode == "tun" {
		requestTunStop(cmd)
		select {
		case <-exited:
			return
		case <-time.After(3 * time.Second):
		}
	}
	_ = cmd.Process.Kill()
	<-exited
}
