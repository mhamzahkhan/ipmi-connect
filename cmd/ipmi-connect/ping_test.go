package main

import (
	"context"
	"net"
	"testing"
)

func TestWebAddress(t *testing.T) {
	tests := []struct{ host, want string }{
		{"192.0.2.10", "192.0.2.10:443"},
		{"192.0.2.10:8443", "192.0.2.10:8443"},
		{"2001:db8::1", "[2001:db8::1]:443"},
		{"[2001:db8::1]:8443", "[2001:db8::1]:8443"},
		{"bmc.example", "bmc.example:443"},
	}
	for _, tt := range tests {
		if got := webAddress(tt.host); got != tt.want {
			t.Errorf("webAddress(%q) = %q, want %q", tt.host, got, tt.want)
		}
	}
}

func TestPingBMCTimesAConnect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	rtt, err := pingBMC(context.Background(), addr)
	if err != nil || rtt <= 0 {
		t.Fatalf("pingBMC = %v, %v; want a positive round trip", rtt, err)
	}
	_ = ln.Close()
	if _, err := pingBMC(context.Background(), addr); err == nil {
		t.Error("pingBMC succeeded with nothing listening")
	}
}
