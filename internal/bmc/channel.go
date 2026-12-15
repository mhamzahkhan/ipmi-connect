package bmc

import (
	"context"
	"crypto/tls"
	"net"
	"strconv"
)

// ChannelDialer opens a dedicated BMC socket. Plain is an explicit opt-in;
// a failed TLS handshake is never retried in plaintext.
type ChannelDialer struct {
	TLS         TLSPolicy
	Plain       bool
	DialContext func(context.Context, string, string) (net.Conn, error) // nil uses net.Dialer
}

func (d ChannelDialer) Dial(ctx context.Context, host string, port int, endpoint string) (net.Conn, error) {
	name := HostName(host)
	dial := d.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(name, strconv.Itoa(port)))
	if err != nil || d.Plain {
		return conn, err
	}
	cfg := &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12}
	if d.TLS != nil {
		if custom := d.TLS(endpoint); custom != nil {
			cfg = custom.Clone()
			if cfg.ServerName == "" {
				cfg.ServerName = name
			}
		}
	}
	secured := tls.Client(conn, cfg)
	if err := secured.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return secured, nil
}

// CloseChannel interrupts pending reads and writes without waiting to send a TLS close alert.
func CloseChannel(conn net.Conn) error {
	if secured, ok := conn.(*tls.Conn); ok {
		return secured.NetConn().Close()
	}
	return conn.Close()
}
