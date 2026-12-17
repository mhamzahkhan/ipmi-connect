package main

import (
	"context"
	"net"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

const (
	pingInterval = 5 * time.Second
	pingTimeout  = 3 * time.Second
)

// webAddress returns host:port for the BMC's web server, preserving an explicit port.
func webAddress(host, defaultPort string) string {
	if name, port, err := net.SplitHostPort(host); err == nil {
		return net.JoinHostPort(name, port)
	}
	return net.JoinHostPort(bmc.HostName(host), defaultPort)
}

// pingBMC times a TCP connect to addr: one SYN/SYN-ACK round trip. Nothing is sent, so the BMC
// sees no login or TLS handshake.
func pingBMC(ctx context.Context, addr string) (time.Duration, error) {
	d := net.Dialer{Timeout: pingTimeout}
	start := time.Now()
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	rtt := time.Since(start)
	_ = conn.Close()
	return rtt, nil
}

// reportPing measures the round trip to the BMC every pingInterval until ctx ends and passes
// it to set; a failed connect reports 0, which the page shows as unknown.
func reportPing(ctx context.Context, addr string, set func(time.Duration)) {
	t := time.NewTicker(pingInterval)
	defer t.Stop()
	for {
		rtt, err := pingBMC(ctx, addr)
		if err != nil {
			rtt = 0
		}
		set(rtt)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
