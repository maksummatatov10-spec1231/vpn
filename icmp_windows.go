package main

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"
	"unsafe"
)

var ipHelper = syscall.NewLazyDLL("iphlpapi.dll")
var icmpCreateFile = ipHelper.NewProc("IcmpCreateFile")
var icmp6CreateFile = ipHelper.NewProc("Icmp6CreateFile")
var icmpCloseHandle = ipHelper.NewProc("IcmpCloseHandle")
var icmpSendEcho = ipHelper.NewProc("IcmpSendEcho")
var icmp6SendEcho2 = ipHelper.NewProc("Icmp6SendEcho2")

const afInet6 = 23

type echoAddress6 struct {
	Family  uint16
	Port    uint16
	Flow    uint32
	Address [16]byte
	Scope   uint32
}

func pingICMP(ctx context.Context, host string) (*int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, errors.New("ICMP: DNS не ответил вовремя")
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("ICMP: не удалось определить IP-адрес сервера")
	}
	// Try at most one address per family, with a shared probe deadline.
	var addrs []netip.Addr
	seen := map[bool]bool{}
	for _, ip := range ips {
		ip = ip.Unmap()
		if ip.Zone() != "" || seen[ip.Is4()] {
			continue
		}
		seen[ip.Is4()] = true
		addrs = append(addrs, ip)
	}
	deadline, _ := ctx.Deadline()
	var last error
	for i, ip := range addrs {
		if ctx.Err() != nil {
			break
		}
		timeout := max(1, time.Until(deadline).Milliseconds()/int64(len(addrs)-i))
		ms, e := windowsEcho(ip, uint32(timeout))
		if ctx.Err() == context.Canceled {
			return nil, ctx.Err()
		}
		if ms != nil {
			return ms, nil
		}
		last = e
	}
	if ctx.Err() == context.Canceled {
		return nil, ctx.Err()
	}
	return nil, last
}

func windowsEcho(ip netip.Addr, timeout uint32) (*int64, error) {
	open := icmpCreateFile
	if ip.Is6() {
		open = icmp6CreateFile
	}
	h, _, _ := open.Call()
	if h == ^uintptr(0) || h == 0 {
		return nil, errors.New("ICMP: Windows не открыл дескриптор проверки")
	}
	defer icmpCloseHandle.Call(h)
	// Synchronous calls are bounded by the Win32 timeout. Use aligned storage
	// sized for either result struct, payload and the documented error padding.
	var reply [64]uint64
	data := [8]byte{'O', 'r', 'b', 'i', 't', 'V', 'P', 'N'}
	var n, status, rtt uintptr
	var callErr error
	if ip.Is4() {
		a := ip.As4()
		n, _, callErr = icmpSendEcho.Call(h, uintptr(binary.LittleEndian.Uint32(a[:])), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, uintptr(unsafe.Pointer(&reply[0])), unsafe.Sizeof(reply), uintptr(timeout))
		// ICMP_ECHO_REPLY begins with IPv4 address, status and RTT.
		status = uintptr(uint32(reply[0] >> 32))
		rtt = uintptr(uint32(reply[1]))
	} else {
		src := echoAddress6{Family: afInet6}
		dst := echoAddress6{Family: afInet6, Address: ip.As16()}
		n, _, callErr = icmp6SendEcho2.Call(h, 0, 0, 0, uintptr(unsafe.Pointer(&src)), uintptr(unsafe.Pointer(&dst)), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, uintptr(unsafe.Pointer(&reply[0])), unsafe.Sizeof(reply), uintptr(timeout))
		// ICMPV6_ECHO_REPLY starts with a 28-byte IPV6_ADDRESS_EX.
		status = uintptr(uint32(reply[3] >> 32))
		rtt = uintptr(uint32(reply[4]))
	}
	if n == 0 {
		if errno, ok := callErr.(syscall.Errno); ok {
			status = uintptr(errno)
		}
		if status == 0 {
			return nil, errors.New("ICMP: Windows не вернул результат")
		}
	}
	switch status {
	case 0:
		ms := max(int64(1), int64(rtt))
		return &ms, nil
	case 11010:
		return nil, errors.New("ICMP: тайм-аут")
	case 11002, 11003, 11004, 11005, 11012, 11018, 11040, 11041, 11042, 11043, 11045:
		return nil, errors.New("ICMP: узел или маршрут недоступен")
	default:
		return nil, errors.New("ICMP: Windows не получил эхо-ответ")
	}
}
