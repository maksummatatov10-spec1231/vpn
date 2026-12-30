//go:build !windows

package main

import (
	"context"
	"errors"
	"os/exec"
)

func enableProxy(dir, addr string) error { return nil }
func restoreProxy(dir string) error      { return nil }
func prepareChild(c *exec.Cmd)           {}
func wasKilled(err error) bool           { return err.Error() == "signal: killed" }

func checkTun(string) error {
	return errors.New("режим Wintun доступен только в Windows")
}
func pingICMP(context.Context, string) (*int64, error) {
	return nil, errors.New("ICMP в этой сборке доступен только в Windows")
}

func openVPNBinary() (string, error) {
	return "", errors.New("эта интеграция OpenVPN доступна только в Windows")
}
func prepareTun(c *exec.Cmd) error { return nil }
func requestTunStop(c *exec.Cmd)   {}
