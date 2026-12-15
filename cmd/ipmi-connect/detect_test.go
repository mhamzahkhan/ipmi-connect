package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

func TestSelectAMIVendor(t *testing.T) {
	tests := []struct {
		name string
		args []string
		open map[int]bool
		want bmc.TargetType
	}{
		{"AMI takes precedence", nil, map[int]bool{7582: true, 7578: true}, "ami"},
		{"shared plaintext port defaults to Dell", nil, map[int]bool{7578: true}, bmc.TargetDell},
		{"force AMI on plaintext-only BMC", []string{"--type", "ami", "--ami-kvm-plain"}, nil, "ami"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectVendor(parseArgs(tt.args).Type, func() bmc.TargetType {
				if len(tt.args) > 0 {
					t.Fatal("explicit vendor triggered probing")
				}
				return detectByPort("192.0.2.10", nil, func(_ string, port int) bool { return tt.open[port] })
			})
			if got != tt.want {
				t.Fatalf("vendor = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAMIPlaintextFlagsAreIndependent(t *testing.T) {
	for _, args := range [][]string{nil, {"--ami-kvm-plain"}, {"--ami-vmedia-plain"}, {"--ami-kvm-plain", "--ami-vmedia-plain"}} {
		opts := parseArgs(args)
		wantKVM := len(args) > 0 && args[0] == "--ami-kvm-plain"
		wantMedia := len(args) > 0 && args[len(args)-1] == "--ami-vmedia-plain"
		if opts.AMIKVMPlain != wantKVM || opts.AMIVMediaPlain != wantMedia {
			t.Errorf("%v gave KVM plain=%t, media plain=%t", args, opts.AMIKVMPlain, opts.AMIVMediaPlain)
		}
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
