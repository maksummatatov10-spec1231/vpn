package main

import "strings"

// Xray loopback is an internal redispatch, not a listener. Support only the
// single-hop failover shape: the first rule catches its private tag and sends
// traffic to a balancer that can select only real proxy outbounds.
func safeLoopback(cfg obj, outs []any) bool {
	var loop obj
	for _, raw := range outs {
		out := object(raw)
		if !canonicalKeys(out, "protocol") {
			return false
		}
		if str(out["protocol"]) == "loopback" {
			if loop != nil {
				return false
			}
			loop = out
		}
	}
	if loop == nil {
		return true
	}
	if len(loop) != 3 || str(loop["tag"]) == "" {
		return false
	}
	settings := object(loop["settings"])
	tag := str(settings["inboundTag"])
	if len(settings) != 1 || tag == "" || tag == "http" || tag == "tun" {
		return false
	}
	for _, alias := range array(cfg["orbitInboundTags"]) {
		if str(alias) == tag {
			return false
		}
	}
	dns := object(cfg["dns"])
	if !canonicalKeys(dns, "tag", "servers") || str(dns["tag"]) == tag {
		return false
	}
	for _, server := range array(dns["servers"]) {
		s := object(server)
		if !canonicalKeys(s, "tag") || str(s["tag"]) == tag {
			return false
		}
	}
	routing := object(cfg["routing"])
	if !canonicalKeys(routing, "rules", "balancers", "script") || routing["script"] != nil {
		return false
	}
	rules := array(routing["rules"])
	if len(rules) == 0 {
		return false
	}
	first := object(rules[0])
	inbound := array(first["inboundTag"])
	target := str(first["balancerTag"])
	if len(first) != 3 || str(first["type"]) != "field" || len(inbound) != 1 || str(inbound[0]) != tag || target == "" {
		return false
	}

	protocols := map[string]string{}
	for _, raw := range outs {
		out := object(raw)
		if !canonicalKeys(out, "tag", "proxySettings") || out["proxySettings"] != nil {
			return false
		}
		name := str(out["tag"])
		if name == "" {
			continue
		}
		if _, exists := protocols[name]; exists {
			return false
		}
		protocols[name] = str(out["protocol"])
	}
	isProxy := func(proto string) bool { return protocolAllowed(proto) && !auxiliaryProtocol(proto) }
	found := false
	for _, raw := range array(routing["balancers"]) {
		b := object(raw)
		if !canonicalKeys(b, "tag", "selector", "fallbackTag") {
			return false
		}
		// Xray keys its selector cache by the comma-joined prefixes.
		// Disallow ambiguous keys while the loopback outbound is present.
		selectors := array(b["selector"])
		if len(selectors) == 0 {
			return false
		}
		for _, v := range selectors {
			if s := str(v); s == "" || strings.Contains(s, ",") {
				return false
			}
		}
		if str(b["tag"]) != target {
			continue
		}
		if found {
			return false
		}
		found = true
		if fallback := str(b["fallbackTag"]); fallback != "" && !isProxy(protocols[fallback]) {
			return false
		}
		matched := false
		for name, proto := range protocols {
			for _, v := range selectors {
				if !strings.HasPrefix(name, str(v)) {
					continue
				}
				if !isProxy(proto) {
					return false
				}
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return found
}

func canonicalKeys(o obj, keys ...string) bool {
	for k := range o {
		for _, key := range keys {
			if k != key && strings.EqualFold(k, key) {
				return false
			}
		}
	}
	return true
}
