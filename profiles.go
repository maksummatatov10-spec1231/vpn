package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

type obj = map[string]any

const importLimit = 2 << 20
const maxProfiles = 1500

type Profile struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Network  string `json:"network"`
	Security string `json:"security"`
	Config   obj    `json:"config"`
}
type Import struct {
	Profiles []Profile `json:"profiles"`
	Skipped  int       `json:"skipped"`
}

func object(v any) obj  { o, _ := v.(map[string]any); return o }
func array(v any) []any { a, _ := v.([]any); return a }
func str(v any) string  { s, _ := v.(string); return s }
func value(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
func portNumber(v any) int {
	p, _ := strconv.Atoi(fmt.Sprint(v))
	if p < 1 || p > 65535 {
		return 0
	}
	return p
}
func base64Text(s string) (string, error) {
	for _, e := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := e.DecodeString(strings.TrimRight(s, "=")); err == nil {
			return string(b), nil
		}
	}
	return "", errors.New("invalid base64")
}
func validHost(h string) bool {
	if net.ParseIP(h) != nil {
		return true
	}
	if h == "" || len(h) > 253 {
		return false
	}
	for _, p := range strings.Split(strings.TrimSuffix(h, "."), ".") {
		if len(p) == 0 || len(p) > 63 || p[0] == '-' || p[len(p)-1] == '-' {
			return false
		}
		for _, c := range p {
			if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-", c) {
				return false
			}
		}
	}
	return true
}
func protocolAllowed(s string) bool {
	switch s {
	case "vless", "vmess", "trojan", "shadowsocks", "hysteria", "socks", "http", "freedom", "blackhole", "dns", "loopback":
		return true
	}
	return false
}
func auxiliaryProtocol(protocol string) bool {
	switch protocol {
	case "freedom", "blackhole", "dns", "loopback":
		return true
	}
	return false
}
func streaming(q url.Values) (obj, error) {
	network := value(q.Get("type"), "tcp")
	security := value(q.Get("security"), "none")
	s := obj{"network": network, "security": security}
	path, host := q.Get("path"), value(q.Get("host"), q.Get("Host"))
	switch network {
	case "tcp", "raw":
		if q.Get("headerType") == "http" {
			s["tcpSettings"] = obj{"header": obj{"type": "http", "request": obj{"path": []string{value(path, "/")}, "headers": obj{"Host": strings.Split(host, ",")}}}}
		}
	case "ws":
		s["wsSettings"] = obj{"path": path, "host": host}
	case "xhttp", "splithttp":
		s["xhttpSettings"] = obj{"path": path, "host": host, "mode": value(q.Get("mode"), "auto")}
		if x := q.Get("extra"); x != "" {
			var extra obj
			if json.Unmarshal([]byte(x), &extra) != nil {
				return nil, errors.New("invalid xhttp extra")
			}
			object(s["xhttpSettings"])["extra"] = extra
		}
	case "grpc":
		s["grpcSettings"] = obj{"serviceName": value(q.Get("serviceName"), path), "authority": q.Get("authority"), "multiMode": q.Get("mode") == "multi"}
	case "httpupgrade":
		s["httpupgradeSettings"] = obj{"path": path, "host": host}
	case "kcp":
		s["kcpSettings"] = obj{"seed": q.Get("seed")}
	case "hysteria":
	default:
		return nil, errors.New("unsupported transport")
	}
	switch security {
	case "none":
	case "tls":
		t := obj{"serverName": q.Get("sni"), "fingerprint": q.Get("fp")}
		if alpn := q.Get("alpn"); alpn != "" {
			t["alpn"] = strings.Split(alpn, ",")
		}
		s["tlsSettings"] = t
	case "reality":
		s["realitySettings"] = obj{"serverName": q.Get("sni"), "fingerprint": value(q.Get("fp"), "chrome"), "password": q.Get("pbk"), "shortId": q.Get("sid"), "spiderX": q.Get("spx"), "mldsa65Verify": q.Get("pqv")}
	default:
		return nil, errors.New("unsupported security")
	}
	return s, nil
}
func parseLink(raw string) (Profile, error) {
	bad := errors.New("unsupported or malformed link")
	scheme, data, ok := strings.Cut(raw, "://")
	if !ok {
		return Profile{}, bad
	}
	scheme = strings.ToLower(scheme)
	var name, host string
	var p int
	var settings, stream obj
	switch scheme {
	case "vmess":
		main, frag, _ := strings.Cut(data, "#")
		encoded, _, _ := strings.Cut(main, "?")
		text, err := base64Text(encoded)
		if err != nil {
			return Profile{}, bad
		}
		var v obj
		if json.Unmarshal([]byte(text), &v) != nil || str(v["id"]) == "" {
			return Profile{}, bad
		}
		decodedName, _ := url.PathUnescape(frag)
		name, host, p = value(decodedName, str(v["ps"])), str(v["add"]), portNumber(v["port"])
		aid, _ := strconv.Atoi(fmt.Sprint(v["aid"]))
		if aid != 0 {
			return Profile{}, bad
		}
		q := url.Values{}
		for k, v := range map[string]string{"type": str(v["net"]), "security": str(v["tls"]), "host": str(v["host"]), "path": str(v["path"]), "sni": str(v["sni"]), "fp": str(v["fp"]), "alpn": str(v["alpn"]), "headerType": str(v["type"])} {
			q.Set(k, v)
		}
		stream, err = streaming(q)
		if err != nil {
			return Profile{}, err
		}
		settings = obj{"address": host, "port": p, "id": str(v["id"]), "security": value(str(v["scy"]), "auto")}
	case "ss":
		scheme = "shadowsocks"
		main, frag, _ := strings.Cut(data, "#")
		name, _ = url.PathUnescape(frag)
		main, query, _ := strings.Cut(main, "?")
		q, err := url.ParseQuery(query)
		if err != nil {
			return Profile{}, bad
		}
		main = strings.TrimSuffix(main, "/")
		if !strings.Contains(main, "@") {
			main, err = base64Text(main)
			if err != nil {
				return Profile{}, bad
			}
		}
		at := strings.LastIndex(main, "@")
		if at < 0 {
			return Profile{}, bad
		}
		credentials, server := main[:at], main[at+1:]
		credentials, err = url.PathUnescape(credentials)
		if err != nil {
			return Profile{}, bad
		}
		if !strings.Contains(credentials, ":") {
			credentials, err = base64Text(credentials)
			if err != nil {
				return Profile{}, bad
			}
		}
		method, password, ok := strings.Cut(credentials, ":")
		if !ok || password == "" || method == "" {
			return Profile{}, bad
		}
		var port string
		host, port, err = net.SplitHostPort(server)
		if err != nil {
			return Profile{}, bad
		}
		p = portNumber(port)
		settings = obj{"address": host, "port": p, "method": method, "password": password}
		if plugin := q.Get("plugin"); plugin != "" {
			parts := strings.Split(plugin, ";")
			if parts[0] != "v2ray-plugin" {
				return Profile{}, bad
			}
			transport := url.Values{"type": {"ws"}}
			for _, opt := range parts[1:] {
				k, v, _ := strings.Cut(opt, "=")
				switch k {
				case "mode":
					if v != "websocket" {
						return Profile{}, bad
					}
				case "host":
					transport.Set("host", v)
					transport.Set("sni", v)
				case "path":
					transport.Set("path", v)
				case "tls":
					if v != "false" && v != "0" {
						transport.Set("security", "tls")
					}
				case "obfs":
					if v != "websocket" && v != "ws" && v != "" {
						return Profile{}, bad
					}
				case "obfs-host":
					if transport.Get("host") == "" {
						transport.Set("host", v)
					}
				case "":
				default:
					return Profile{}, bad
				}
			}
			stream, err = streaming(transport)
			if err != nil {
				return Profile{}, err
			}
		}
	case "socks", "socks5":
		u, err := url.Parse(raw)
		if err != nil {
			return Profile{}, bad
		}
		scheme = "socks"
		name, host, p = u.Fragment, u.Hostname(), portNumber(u.Port())
		if p == 0 && u.Port() == "" {
			p = 1080
		}
		settings = obj{"address": host, "port": p}
		if u.User != nil {
			pass, ok := u.User.Password()
			if u.User.Username() == "" || !ok {
				return Profile{}, bad
			}
			settings["user"] = u.User.Username()
			settings["pass"] = pass
		}
	case "vless", "trojan", "hysteria2", "hy2":
		u, err := url.Parse(raw)
		if err != nil || u.User == nil || u.User.Username() == "" {
			return Profile{}, bad
		}
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return Profile{}, bad
		}
		name, host, p = u.Fragment, u.Hostname(), portNumber(u.Port())
		secret := u.User.Username()
		if scheme == "hysteria2" || scheme == "hy2" {
			if p == 0 && u.Port() == "" {
				p = 443
			}
			if q.Get("obfs") != "" || q.Get("mport") != "" || q.Get("pinSHA256") != "" {
				return Profile{}, bad
			}
			scheme = "hysteria"
			q.Set("security", "tls")
			q.Set("type", "hysteria")
		}
		if scheme == "trojan" && q.Get("security") == "" {
			q.Set("security", "tls")
		}
		stream, err = streaming(q)
		if err != nil {
			return Profile{}, err
		}
		switch scheme {
		case "vless":
			settings = obj{"address": host, "port": p, "id": secret, "flow": q.Get("flow"), "encryption": value(q.Get("encryption"), "none")}
		case "trojan":
			settings = obj{"address": host, "port": p, "password": secret}
		case "hysteria":
			settings = obj{"address": host, "port": p, "version": 2}
			stream["hysteriaSettings"] = obj{"version": 2, "auth": secret}
		}
	default:
		return Profile{}, bad
	}
	if !validHost(host) || p == 0 {
		return Profile{}, bad
	}
	out := obj{"protocol": scheme, "settings": settings, "tag": "proxy"}
	if stream != nil {
		out["streamSettings"] = stream
	}
	return fromConfig(obj{"remarks": name, "outbounds": []any{out}})
}

// Do not allow imported profiles to create arbitrary listeners or use local files.
func safeFields(v any, depth int) bool {
	if depth > 50 {
		return false
	}
	switch x := v.(type) {
	case []any:
		for _, n := range x {
			if !safeFields(n, depth+1) {
				return false
			}
		}
	case map[string]any:
		for k, n := range x {
			switch strings.ToLower(k) {
			case "certificatefile", "keyfile", "masterkeylog", "echserverkeys", "echsockopt", "echkeyset", "echforcequery", "masquerade", "customfile", "filename", "redirect", "sendthrough", "addressportstrategy", "downloadsettings", "interface", "tproxy", "acceptproxyprotocol", "verifyclientcertificate", "dialerproxy", "unix", "securitykeyfile", "file", "pinnedpeercertificates":
				return false
			}
			if !safeFields(n, depth+1) {
				return false
			}
		}
	case string:
		if strings.HasPrefix(x, "ext:") || strings.ContainsRune(x, 0) {
			return false
		}
	}
	return true
}

// Only remember listener tags; never use addresses, ports or settings from an
// imported inbound. Metadata survives save/load and is removed before Xray.
func importedInboundTags(c obj) []any {
	seen := map[string]bool{}
	tags := []any{}
	add := func(tag string) {
		if tag != "" && len(tag) <= 128 && !strings.ContainsAny(tag, "\x00\r\n") && !seen[tag] && len(tags) < 128 {
			seen[tag] = true
			tags = append(tags, tag)
		}
	}
	for _, raw := range array(c["orbitInboundTags"]) {
		add(str(raw))
	}
	for _, raw := range array(c["inbounds"]) {
		in := object(raw)
		switch str(in["protocol"]) {
		case "http", "socks", "mixed", "tun":
			add(str(in["tag"]))
		}
	}
	return tags
}

func fromConfig(c obj) (Profile, error) {
	invalid := errors.New("профиль не содержит поддерживаемый безопасный сервер Xray")
	cfg := obj{}
	for _, k := range []string{"outbounds", "routing", "dns", "observatory", "burstObservatory"} {
		if v, ok := c[k]; ok && v != nil {
			cfg[k] = v
		}
	}
	if tags := importedInboundTags(c); len(tags) > 0 {
		cfg["orbitInboundTags"] = tags
	}
	if !safeFields(cfg, 0) {
		return Profile{}, invalid
	}
	outs := array(cfg["outbounds"])
	if len(outs) == 0 || len(outs) > 128 || !safeLoopback(cfg, outs) {
		return Profile{}, invalid
	}
	profile := Profile{Config: cfg}
	var hasPrimary bool
	for i, v := range outs {
		out := object(v)
		protocol := str(out["protocol"])
		if !protocolAllowed(protocol) {
			return Profile{}, invalid
		}
		if auxiliaryProtocol(protocol) {
			if i == 0 {
				return Profile{}, invalid
			}
			continue
		}
		settings := object(out["settings"])
		target := settings
		for _, k := range []string{"vnext", "servers"} {
			if l := array(settings[k]); len(l) > 0 {
				target = object(l[0])
				break
			}
		}
		host, port := strings.Trim(str(target["address"]), "[]"), portNumber(target["port"])
		if !validHost(host) || port == 0 {
			return Profile{}, invalid
		}
		if !hasPrimary {
			p := object(out["streamSettings"])
			profile.Host, profile.Port, profile.Protocol, profile.Network, profile.Security = host, port, protocol, value(str(p["network"]), "tcp"), value(str(p["security"]), "none")
			hasPrimary = true
		}
	}
	if !hasPrimary {
		return Profile{}, invalid
	}
	profile.Name = value(strings.TrimSpace(str(c["remarks"])), value(strings.TrimSpace(str(c["name"])), profile.Host))
	r := []rune(profile.Name)
	if len(r) > 100 {
		profile.Name = string(r[:100])
	}
	return profile, nil
}
func parseImport(s string) (Import, error) {
	s = strings.TrimSpace(strings.TrimPrefix(s, "\uFEFF"))
	result := Import{Profiles: []Profile{}}
	if len(s) == 0 || len(s) > importLimit {
		return result, errors.New("пустой файл или размер больше 2 МБ")
	}
	// Subscription metadata lines precede URI lists and occasionally JSON.
	for strings.HasPrefix(s, "#") {
		_, s, _ = strings.Cut(s, "\n")
		s = strings.TrimSpace(s)
	}
	if strings.HasPrefix(s, "[") || strings.HasPrefix(s, "{") {
		var payload any
		if json.Unmarshal([]byte(s), &payload) != nil {
			return result, errors.New("некорректный JSON: нужен исходный файл Xray без разметки")
		}
		candidates := array(payload)
		if c := object(payload); c != nil {
			candidates = []any{c}
		}
		for _, v := range candidates {
			p, err := fromConfig(object(v))
			if err != nil || len(result.Profiles) >= maxProfiles {
				result.Skipped++
				continue
			}
			result.Profiles = append(result.Profiles, p)
		}
	} else {
		if !strings.Contains(s, "://") {
			if decoded, e := base64Text(strings.Join(strings.Fields(s), "")); e == nil && strings.Contains(decoded, "://") {
				s = decoded
			}
		}
		for _, l := range strings.Split(s, "\n") {
			l = strings.TrimSpace(l)
			if l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			p, err := parseLink(l)
			if err != nil || len(result.Profiles) >= maxProfiles {
				result.Skipped++
				continue
			}
			result.Profiles = append(result.Profiles, p)
		}
	}
	if len(result.Profiles) == 0 {
		return result, errors.New("не найдено поддерживаемых профилей. Для закрытой подписки нужен открытый URL или экспорт TXT/JSON")
	}
	return result, nil
}
