package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var wininet = syscall.NewLazyDLL("wininet.dll").NewProc("InternetSetOptionW")
var advapi = syscall.NewLazyDLL("advapi32.dll")
var setValue = advapi.NewProc("RegSetValueExW")
var delValue = advapi.NewProc("RegDeleteValueW")
var proxyMu sync.Mutex
var proxyNames = []string{"ProxyServer", "AutoConfigURL", "ProxyEnable"}

const proxyKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

type setting struct {
	Exists bool
	Type   uint32
	Data   []byte
}
type journal struct {
	Previous map[string]setting
	Managed  setting
}

var proxyError = errors.New("не удалось изменить системный прокси Windows; проверьте параметры прокси")

func openKey() (syscall.Handle, error) {
	p, _ := syscall.UTF16PtrFromString(proxyKey)
	var k syscall.Handle
	e := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, p, 0, syscall.KEY_QUERY_VALUE|syscall.KEY_SET_VALUE, &k)
	return k, e
}
func winRead(k syscall.Handle, name string) (setting, error) {
	p, _ := syscall.UTF16PtrFromString(name)
	var s setting
	var n uint32
	e := syscall.RegQueryValueEx(k, p, nil, &s.Type, nil, &n)
	if e == syscall.ERROR_FILE_NOT_FOUND {
		return s, nil
	}
	if e != nil || n > 65536 {
		return s, proxyError
	}
	s.Exists = true
	s.Data = make([]byte, n)
	if n > 0 {
		e = syscall.RegQueryValueEx(k, p, nil, &s.Type, &s.Data[0], &n)
	}
	return s, e
}
func winWrite(k syscall.Handle, name string, s setting) error {
	p, _ := syscall.UTF16PtrFromString(name)
	var r uintptr
	if !s.Exists {
		r, _, _ = delValue.Call(uintptr(k), uintptr(unsafe.Pointer(p)))
		if r == uintptr(syscall.ERROR_FILE_NOT_FOUND) {
			r = 0
		}
	} else {
		var b *byte
		if len(s.Data) > 0 {
			b = &s.Data[0]
		}
		r, _, _ = setValue.Call(uintptr(k), uintptr(unsafe.Pointer(p)), 0, uintptr(s.Type), uintptr(unsafe.Pointer(b)), uintptr(len(s.Data)))
	}
	if r != 0 {
		return proxyError
	}
	return nil
}
func updateWininet() { wininet.Call(0, 39, 0, 0); wininet.Call(0, 37, 0, 0) }
func enableProxy(dir, addr string) error {
	proxyMu.Lock()
	defer proxyMu.Unlock()
	k, e := openKey()
	if e != nil {
		return proxyError
	}
	defer syscall.RegCloseKey(k)
	managed := setting{true, syscall.REG_SZ, nil}
	for _, x := range utf16.Encode([]rune(addr + "\x00")) {
		managed.Data = binary.LittleEndian.AppendUint16(managed.Data, x)
	}
	j := journal{map[string]setting{}, managed}
	for _, n := range proxyNames {
		s, e := winRead(k, n)
		if e != nil {
			return proxyError
		}
		j.Previous[n] = s
	}
	b, e := json.Marshal(j)
	if e != nil {
		return e
	}
	if e = atomicFile(filepath.Join(dir, "proxy-recovery.json"), b); e != nil {
		return proxyError
	}
	for i, s := range []setting{managed, {}, {true, syscall.REG_DWORD, []byte{1, 0, 0, 0}}} {
		if e = winWrite(k, proxyNames[i], s); e != nil {
			return e
		}
	}
	updateWininet()
	return nil
}
func restoreProxy(dir string) error {
	proxyMu.Lock()
	defer proxyMu.Unlock()
	path := filepath.Join(dir, "proxy-recovery.json")
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return proxyError
	}
	var j journal
	if json.Unmarshal(b, &j) != nil || !j.Managed.Exists || len(j.Previous) != len(proxyNames) {
		return proxyError
	}
	k, e := openKey()
	if e != nil {
		return proxyError
	}
	defer syscall.RegCloseKey(k)
	s, e := winRead(k, "ProxyServer")
	if e != nil {
		return proxyError
	}
	// If another application changed the proxy endpoint, don't overwrite it.
	if s.Exists && s.Type == j.Managed.Type && string(s.Data) == string(j.Managed.Data) {
		for _, n := range []string{"ProxyEnable", "AutoConfigURL", "ProxyServer"} {
			if e = winWrite(k, n, j.Previous[n]); e != nil {
				return e
			}
		}
		updateWininet()
	}
	if e = os.Remove(path); e != nil && !os.IsNotExist(e) {
		return proxyError
	}
	return nil
}
func prepareChild(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
func wasKilled(err error) bool { e, ok := err.(*exec.ExitError); return ok && e.ExitCode() == 1 }

func checkTun(binary string) error {
	if _, e := os.Stat(filepath.Join(filepath.Dir(binary), "wintun.dll")); e != nil {
		return errors.New("wintun.dll не найден: распакуйте весь архив Orbit VPN")
	}
	shell := syscall.NewLazyDLL("shell32.dll").NewProc("IsUserAnAdmin")
	r, _, _ := shell.Call()
	if r == 0 {
		return errors.New("для TUN перезапустите Orbit VPN от имени администратора")
	}
	return nil
}
func pingICMP(ctx context.Context, host string) (any, error) {
	d, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(d, filepath.Join(os.Getenv("SystemRoot"), "System32", "PING.EXE"), "-n", "1", "-w", "2500", host)
	prepareChild(cmd)
	b, e := cmd.Output()
	if e != nil {
		return nil, nil
	}
	match := regexp.MustCompile(`(?im)[=<]\s*(\d+)\s*ms`).FindSubmatch(b)
	if len(match) != 2 { // Time units may be localized (for example, Russian Windows).
		match = regexp.MustCompile(`(?im)[=<]\s*(\d{1,5})[^
\d]{1,12}(?:TTL=|$)`).FindSubmatch(b)
	}
	if len(match) != 2 {
		return nil, nil
	}
	value, e := strconv.Atoi(string(match[1]))
	if e != nil {
		return nil, nil
	}
	return max(1, value), nil
}

func isAdmin() bool {
	r, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("IsUserAnAdmin").Call()
	return r != 0
}
func openVPNBinary() (string, error) {
	if !isAdmin() {
		return "", errors.New("для OpenVPN запустите Orbit VPN от имени администратора")
	}
	for _, env := range []string{"ProgramW6432", "ProgramFiles"} {
		root := os.Getenv(env)
		if root == "" {
			continue
		}
		path := filepath.Join(root, "OpenVPN", "bin", "openvpn.exe")
		if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", errors.New("установите OpenVPN Community Edition для Windows с драйвером туннеля")
}

var consoleOnce sync.Once
var consoleReady bool
var kernel32 = syscall.NewLazyDLL("kernel32.dll")

func prepareTun(c *exec.Cmd) error {
	consoleOnce.Do(func() {
		if r, _, _ := kernel32.NewProc("GetConsoleCP").Call(); r != 0 {
			consoleReady = true
			return
		}
		// A private console lets us give Xray a graceful Ctrl+Break on disconnect.
		if r, _, _ := kernel32.NewProc("AllocConsole").Call(); r != 0 {
			consoleReady = true
			if w, _, _ := kernel32.NewProc("GetConsoleWindow").Call(); w != 0 {
				syscall.NewLazyDLL("user32.dll").NewProc("ShowWindow").Call(w, 0)
			}
		}
	})
	if !consoleReady {
		return errors.New("не удалось создать управляющую консоль TUN")
	}
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	return nil
}
func requestTunStop(c *exec.Cmd) {
	kernel32.NewProc("GenerateConsoleCtrlEvent").Call(syscall.CTRL_BREAK_EVENT, uintptr(c.Process.Pid))
}
