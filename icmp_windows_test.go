package main

import (
	"context"
	"net"
	"testing"
)

func TestNativeICMPLoopback(t *testing.T) {
	for _, tc := range []struct{ network, host string }{{"tcp4", "127.0.0.1"}, {"tcp6", "::1"}} {
		t.Run(tc.network, func(t *testing.T) {
			l, err := net.Listen(tc.network, net.JoinHostPort(tc.host, "0"))
			if err != nil {
				t.Skipf("loopback family disabled: %v", err)
			}
			l.Close()
			report, err := (&tunnel{}).probe(t.Context(), probeRequest{Host: tc.host, Method: "icmp", Attempts: 2})
			if err != nil || report.Method != "icmp" || len(report.Samples) != 2 {
				t.Fatalf("native report: %+v %v", report, err)
			}
			for _, v := range report.Samples {
				if v == nil || *v < 1 {
					t.Fatalf("loopback did not respond: %+v", report)
				}
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := pingICMP(ctx, "127.0.0.1"); err != context.Canceled {
		t.Fatalf("cancelled probe: %v", err)
	}
}
