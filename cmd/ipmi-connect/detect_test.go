package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/trust"
)

func TestSelectTrustedVendor(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		openPort   int
		accept     bool
		wantVendor bmc.TargetType
		wantEvents []string
	}{
		{"explicit AMI uses HTTP", []string{"--type", "AMI", "--allow-insecure-channels"}, 0, false, bmc.TargetAMI, nil},
		{"auto AMI uses HTTP", []string{"--allow-insecure-channels"}, 7582, false, bmc.TargetAMI, []string{"AMI port"}},
		{"explicit AMI defaults to HTTPS", []string{"--type", "ami"}, 0, false, "", []string{"trust prompt"}},
		{"auto AMI defaults to HTTPS", nil, 7582, true, bmc.TargetAMI, []string{"AMI port", "trust prompt"}},
		{"explicit Dell requires trust", []string{"--type", "dell", "--allow-insecure-channels"}, 0, false, "", []string{"trust prompt"}},
		{"explicit Supermicro requires trust", []string{"--type", "supermicro", "--allow-insecure-channels"}, 0, false, "", []string{"trust prompt"}},
		{"auto Dell requires trust", []string{"--allow-insecure-channels"}, 7578, false, "", []string{"AMI port", "trust prompt"}},
		{"auto Supermicro requires trust", []string{"--allow-insecure-channels"}, 5900, false, "", []string{"AMI port", "trust prompt"}},
		{"shared plaintext port defaults to Dell after trust", []string{"--allow-insecure-channels"}, 7578, true, bmc.TargetDell, []string{"AMI port", "trust prompt", "other port"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			web := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("unexpected web request before startup completed: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}))
			t.Cleanup(web.Close)
			opts := parseArgs(append([]string{web.Listener.Addr().String()}, tt.args...))
			policy, err := newTrustPolicy(trust.NewMemoryStore(), opts.Host, opts)
			if err != nil {
				t.Fatal(err)
			}
			var events []string
			got, err := selectTrustedVendor(t.Context(), opts, policy, func(string) bool {
				events = append(events, "trust prompt")
				return tt.accept
			}, func(_ string, port int) bool {
				if port == 7582 {
					events = append(events, "AMI port")
				} else {
					events = append(events, "other port")
				}
				return port == tt.openPort
			})
			if tt.wantVendor == "" {
				if !errors.Is(err, errNotTrusted) {
					t.Fatalf("expected trust rejection, got %v", err)
				}
			} else if err != nil || got != tt.wantVendor {
				t.Fatalf("vendor = %q, error = %v; want %q", got, err, tt.wantVendor)
			}
			if !slices.Equal(events, tt.wantEvents) {
				t.Fatalf("startup events = %v, want %v", events, tt.wantEvents)
			}
		})
	}
}

func TestIsIDRAC(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{
			name:   "iDRAC8 discover reply",
			status: http.StatusOK,
			body:   `<?xml version="1.0" encoding="UTF-8"?><DISCOVER><RESP><RC>0x0</RC><ENDPOINTTYPE>iDRAC8</ENDPOINTTYPE><ENDPOINTVER>1.00</ENDPOINTVER></RESP></DISCOVER>`,
			want:   true,
		},
		{
			name:   "iDRAC7 discover reply",
			status: http.StatusOK,
			body:   `<DISCOVER><RESP><ENDPOINTTYPE>iDRAC7</ENDPOINTTYPE></RESP></DISCOVER>`,
			want:   true,
		},
		{name: "no discover endpoint", status: http.StatusNotFound, body: "not found", want: false},
		{name: "unrelated page", status: http.StatusOK, body: "<html>login</html>", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/cgi-bin/discover" {
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()

			if got := isIDRAC(srv.Listener.Addr().String(), bmc.UnverifiedTLS); got != tt.want {
				t.Errorf("isIDRAC = %v, want %v", got, tt.want)
			}
		})
	}
}
