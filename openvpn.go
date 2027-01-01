package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Accept standalone certificate profiles. File references, scripts, plugins, and
// options that reconfigure the local management channel are intentionally rejected.
var ovpnArgs = regexp.MustCompile(`^[A-Za-z0-9 .:/_+@=,\[\]-]*$`)

func parseOVPN(raw string) (Profile, error) {
	bad := errors.New("нужен автономный профиль OpenVPN: client, dev tun, remote и встроенные <ca>, <cert>, <key>; файлы, скрипты и логин/пароль не поддерживаются")
	if len(raw) == 0 || len(raw) > importLimit {
		return Profile{}, bad
	}
	profile := Profile{Name: "OpenVPN", Protocol: "openvpn", Security: "tls", Network: "udp"}
	var cleaned strings.Builder
	tag := ""
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimPrefix(raw, "\uFEFF"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if tag != "" {
			if line == "</"+tag+">" {
				tag = ""
			} else if strings.ContainsAny(line, "<>\x00") {
				return Profile{}, bad
			}
			cleaned.WriteString(line + "\n")
			continue
		}
		if strings.HasPrefix(line, "<") {
			switch line {
			case "<ca>", "<cert>", "<key>", "<tls-crypt>", "<tls-crypt-v2>", "<tls-auth>":
			default:
				return Profile{}, bad
			}
			tag = strings.Trim(line, "<>")
			if seen[tag] {
				return Profile{}, bad
			}
			seen[tag] = true
			cleaned.WriteString(line + "\n")
			continue
		}
		fields := strings.Fields(line)
		key := fields[0]
		args := fields[1:]
		if !ovpnArgs.MatchString(strings.Join(args, " ")) {
			return Profile{}, bad
		}
		switch key {
		case "client":
			if len(args) != 0 {
				return Profile{}, bad
			}
			seen[key] = true
		case "dev":
			if len(args) != 1 || args[0] != "tun" {
				return Profile{}, bad
			}
			seen[key] = true
		case "remote":
			if len(args) < 1 || len(args) > 3 || !validHost(strings.Trim(args[0], "[]")) {
				return Profile{}, bad
			}
			p := 1194
			if len(args) > 1 {
				p = portNumber(args[1])
			}
			if p == 0 || (len(args) > 2 && !ovpnProtocol(args[2])) {
				return Profile{}, bad
			}
			if profile.Host == "" {
				profile.Host = strings.Trim(args[0], "[]")
				profile.Port = p
				if len(args) > 2 {
					profile.Network = args[2]
				}
			}
		case "proto":
			if len(args) != 1 || !ovpnProtocol(args[0]) {
				return Profile{}, bad
			}
			profile.Network = args[0]
		case "remote-cert-tls":
			if len(args) != 1 || args[0] != "server" {
				return Profile{}, bad
			}
			continue
		case "nobind", "persist-key", "persist-tun", "resolv-retry", "remote-random", "reneg-sec", "data-ciphers", "data-ciphers-fallback", "auth", "auth-nocache", "cipher", "verb", "tls-version-min", "tls-version-max", "key-direction", "explicit-exit-notify", "verify-x509-name", "connect-retry", "connect-retry-max", "connect-timeout", "keepalive", "ping", "ping-restart", "mssfix", "tun-mtu", "sndbuf", "rcvbuf", "pull", "redirect-gateway", "block-outside-dns", "route-nopull", "route", "route-ipv6", "dhcp-option":
		default:
			return Profile{}, fmt.Errorf("директива OpenVPN «%s» не поддерживается", key)
		}
		cleaned.WriteString(strings.Join(fields, " ") + "\n")
	}
	if tag != "" || profile.Host == "" || !seen["ca"] || !seen["cert"] || !seen["key"] || !seen["client"] || !seen["dev"] {
		return Profile{}, bad
	}
	profile.Name = profile.Host
	profile.Config = obj{"ovpn": cleaned.String() + "remote-cert-tls server\n"}
	return profile, nil
}
func ovpnProtocol(s string) bool {
	switch s {
	case "udp", "udp4", "udp6", "tcp-client", "tcp4-client", "tcp6-client":
		return true
	}
	return false
}

func (t *tunnel) startOpenVPN(ctx context.Context, id string, p Profile) error {
	if id == "" {
		return errors.New("выберите профиль OpenVPN")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closing || t.installing || t.proc != nil {
		return errors.New("сначала отключите текущее соединение")
	}
	binary, err := openVPNBinary()
	if err != nil {
		return err
	}
	if e := restoreProxy(t.dir); e != nil {
		return e
	}
	stage, err := os.MkdirTemp(t.dir, "openvpn-")
	if err != nil {
		return errors.New("не удалось подготовить OpenVPN")
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(stage)
		}
	}()
	cfg := filepath.Join(stage, "profile.ovpn")
	keyFile := filepath.Join(stage, "management.key")
	var key [32]byte
	rand.Read(key[:])
	secret := hex.EncodeToString(key[:])
	if os.WriteFile(cfg, []byte(str(p.Config["ovpn"])), 0600) != nil || os.WriteFile(keyFile, []byte(secret+"\n"), 0600) != nil {
		return errors.New("не удалось записать временный профиль OpenVPN")
	}
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	addr := listener.Addr().(*net.TCPAddr)
	listener.Close()
	cmd := exec.Command(binary, "--config", cfg, "--script-security", "0", "--management", "127.0.0.1", fmt.Sprint(addr.Port), keyFile, "--management-hold")
	cmd.Dir = filepath.Dir(binary)
	prepareChild(cmd)
	if err = cmd.Start(); err != nil {
		return errors.New("не удалось запустить OpenVPN")
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	abort := func() { _ = cmd.Process.Kill(); <-exited }
	requestCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	dial := net.Dialer{Timeout: 200 * time.Millisecond}
	var c net.Conn
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for c == nil {
		select {
		case <-exited:
			return errors.New("OpenVPN отклонил конфигурацию или не нашёл драйвер")
		case <-requestCtx.Done():
			abort()
			return errors.New("OpenVPN не открыл канал управления")
		case <-tick.C:
			c, _ = dial.DialContext(requestCtx, "tcp4", addr.String())
		}
	}
	reader := bufio.NewReader(c)
	_ = c.SetDeadline(time.Now().Add(38 * time.Second))
	_, err = fmt.Fprintf(c, "%s\nstate on\nhold release\n", secret)
	for err == nil {
		var line string
		line, err = reader.ReadString('\n')
		if strings.Contains(line, ",CONNECTED,SUCCESS,") {
			break
		}
		if strings.Contains(line, "AUTH_FAILED") || strings.HasPrefix(line, ">PASSWORD:") {
			err = errors.New("authentication")
		}
	}
	if err != nil {
		c.Close()
		abort()
		return errors.New("OpenVPN не подключился: проверьте сервер, сертификаты и драйвер")
	}
	_ = c.SetDeadline(time.Time{})
	// OpenVPN may reopen configuration paths on a reconnect. The files remain
	// in the current user’s app directory until the child exits.
	keep = true
	t.proc = cmd
	t.done = make(chan struct{})
	t.active = id
	t.connected = time.Now()
	t.mode = "openvpn"
	t.status = ""
	t.graceful = func() { _ = c.SetWriteDeadline(time.Now().Add(time.Second)); _, _ = fmt.Fprint(c, "signal SIGTERM\n") }
	go func() {
		for {
			line, e := reader.ReadString('\n')
			if e != nil {
				return
			}
			if !strings.HasPrefix(line, ">STATE:") {
				continue
			}
			fields := strings.Split(line, ",")
			if len(fields) < 2 {
				continue
			}
			t.mu.Lock()
			if t.proc == cmd {
				if fields[1] == "CONNECTED" {
					t.status = ""
				} else if fields[1] == "RECONNECTING" {
					t.status = "OpenVPN переподключается"
				}
			}
			t.mu.Unlock()
		}
	}()
	go func() {
		<-exited
		c.Close()
		_ = os.RemoveAll(stage)
		t.mu.Lock()
		defer t.mu.Unlock()
		t.proc = nil
		t.active = ""
		t.connected = time.Time{}
		t.mode = ""
		t.graceful = nil
		t.status = "OpenVPN остановился"
		close(t.done)
	}()
	return nil
}
