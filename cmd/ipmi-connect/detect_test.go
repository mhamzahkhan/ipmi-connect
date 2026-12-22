package main

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/trust"
)

func TestAutoDetectMegaRACWithCustomKVMPort(t *testing.T) {
	web := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected probe: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Server", "lighttpd/1.4.23")
		w.Header().Set("Content-Encoding", "gzip")
		writer := gzip.NewWriter(w)
		_, _ = io.WriteString(writer, "<html><title>Megarac SP</title></html>")
		_ = writer.Close()
	}))
	defer web.Close()
	opts := parseArgs([]string{strings.TrimPrefix(web.URL, "https://"), "--allow-insecure-channels"})
	policy, err := newTrustPolicy(trust.NewMemoryStore(), opts.Host, opts)
	if err != nil {
		t.Fatal(err)
	}
	got, useHTTP, err := selectTrustedVendor(t.Context(), opts, policy, func(string) bool { return true }, func(_ string, port int) bool {
		return port == 7578
	})
	if err != nil || got != bmc.TargetAMI || useHTTP {
		t.Fatalf("vendor = %q, HTTP = %t, error = %v; want AMI over HTTPS", got, useHTTP, err)
	}
}

func TestSelectTrustedVendor(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		openPort   int
		accept     bool
		wantVendor bmc.TargetType
		wantEvents []string
	}{
		{"explicit AMI prefers HTTPS", []string{"--type", "AMI", "--allow-insecure-channels"}, 0, true, bmc.TargetAMI, []string{"trust prompt"}},
		{"plaintext media still requires HTTPS trust", []string{"--type", "ami", "--allow-insecure-channels"}, 0, false, "", []string{"trust prompt"}},
		{"explicit AMI defaults to HTTPS", []string{"--type", "ami"}, 0, false, "", []string{"trust prompt"}},
		{"auto AMI falls back to default port after trust", nil, 7582, true, bmc.TargetAMI, []string{"trust prompt", "AMI port"}},
		{"explicit Dell requires trust", []string{"--type", "dell", "--allow-insecure-channels"}, 0, false, "", []string{"trust prompt"}},
		{"explicit Supermicro requires trust", []string{"--type", "supermicro", "--allow-insecure-channels"}, 0, false, "", []string{"trust prompt"}},
		{"auto Dell requires trust", []string{"--allow-insecure-channels"}, 7578, false, "", []string{"trust prompt"}},
		{"auto Supermicro requires trust", []string{"--allow-insecure-channels"}, 5900, false, "", []string{"trust prompt"}},
		{"shared plaintext port falls back to Dell after trust", []string{"--allow-insecure-channels"}, 7578, true, bmc.TargetDell, []string{"trust prompt", "AMI port", "other port"}},
		{"standard RFB port falls back to Supermicro after trust", nil, 5900, true, bmc.TargetSupermicro, []string{"trust prompt", "AMI port", "other port", "other port"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			web := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !tt.accept {
					t.Errorf("unexpected HTTPS request: %s %s", r.Method, r.URL.Path)
				}
				http.NotFound(w, r)
			}))
			t.Cleanup(web.Close)
			opts := parseArgs(append([]string{web.Listener.Addr().String()}, tt.args...))
			policy, err := newTrustPolicy(trust.NewMemoryStore(), opts.Host, opts)
			if err != nil {
				t.Fatal(err)
			}
			var events []string
			got, useHTTP, err := selectTrustedVendor(t.Context(), opts, policy, func(string) bool {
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
			if useHTTP {
				t.Fatal("selected HTTP despite an available HTTPS server")
			}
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

func TestMegaRACHTTPFallback(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected HTTP probe: %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Path == "/rpc/WEBSES/validate.asp" {
			_, _ = io.WriteString(w, `WEBVAR_JSONVAR_WEB_SESSION_VALIDATE = { HAPI_STATUS:9 };`)
			return
		}
		http.NotFound(w, r)
	}))
	defer web.Close()
	for _, tt := range []struct {
		name     string
		args     []string
		wantHTTP bool
	}{
		{"auto", []string{"--allow-insecure-channels"}, true},
		{"explicit AMI", []string{"--type", "ami", "--allow-insecure-channels"}, true},
		{"no permission", nil, false},
		{"other vendor", []string{"--type", "dell", "--allow-insecure-channels"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			opts := parseArgs(append([]string{web.Listener.Addr().String()}, tt.args...))
			got, useHTTP, err := selectTrustedVendor(t.Context(), opts, nil, func(string) bool {
				t.Error("asked for HTTPS trust on a plaintext server")
				return false
			}, func(string, int) bool {
				t.Error("used port fallback on a plaintext server")
				return false
			})
			if useHTTP != tt.wantHTTP {
				t.Fatalf("HTTP = %t, want %t; error = %v", useHTTP, tt.wantHTTP, err)
			}
			if tt.wantHTTP {
				if err != nil || got != bmc.TargetAMI {
					t.Fatalf("vendor = %q, error = %v; want AMI over HTTP", got, err)
				}
			} else if err == nil {
				t.Fatal("accepted HTTP without permission for AMI")
			}
		})
	}
}

func TestHTTPFallbackRequiresMegaRAC(t *testing.T) {
	web := httptest.NewServer(http.NotFoundHandler())
	defer web.Close()
	opts := parseArgs([]string{web.Listener.Addr().String(), "--type", "ami", "--allow-insecure-channels"})
	_, useHTTP, err := selectTrustedVendor(t.Context(), opts, nil, nil, nil)
	if useHTTP || err == nil || !strings.Contains(err.Error(), "MegaRAC over HTTP") {
		t.Fatalf("want both probe failures, got HTTP = %t, error = %v", useHTTP, err)
	}
}

func TestHTTPSUnavailable(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{"closed port", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, true},
		{"dial timeout", &net.OpError{Op: "dial", Err: context.DeadlineExceeded}, true},
		{"TLS read timeout", &net.OpError{Op: "read", Err: context.DeadlineExceeded}, false},
		{"malformed TLS", tls.RecordHeaderError{}, false},
		{"certificate changed", &trust.CertificateChangedError{}, false},
		{"trust declined", errNotTrusted, false},
		{"canceled", context.Canceled, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := httpsUnavailable(tt.err); got != tt.want {
				t.Fatalf("HTTPS unavailable = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestDetectC6220FromRedirect(t *testing.T) {
	web := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Errorf("unexpected probe: %s", r.URL.Path)
		}
		w.Header().Set("Server", "Appweb/3.2")
		w.Header().Set("Location", "/login")
		w.WriteHeader(http.StatusFound)
		_, _ = io.WriteString(w, "<title>MegaRAC SP</title>") // ignore redirect bodies
	}))
	defer web.Close()
	got := detectVendor(t.Context(), web.Listener.Addr().String(), bmc.UnverifiedTLS, func(string, int) bool {
		t.Error("used port fallback despite Appweb header")
		return false
	})
	if got != bmc.TargetDell {
		t.Fatalf("vendor = %q, want Dell", got)
	}
}

func TestUnknownVendorDoesNotFollowRedirect(t *testing.T) {
	web := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "lighttpd")
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/redirected", http.StatusFound)
		case "/redirected":
			t.Error("probe followed a redirect")
		default:
			http.NotFound(w, r)
		}
	}))
	defer web.Close()
	opts := parseArgs([]string{strings.TrimPrefix(web.URL, "https://")})
	policy, err := newTrustPolicy(trust.NewMemoryStore(), opts.Host, opts)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = selectTrustedVendor(t.Context(), opts, policy, func(string) bool { return true }, func(string, int) bool { return false })
	if err == nil || !strings.Contains(err.Error(), "--type") {
		t.Fatalf("expected a manual vendor hint, got %v", err)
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

			if got := isIDRAC(t.Context(), srv.Listener.Addr().String(), bmc.UnverifiedTLS); got != tt.want {
				t.Errorf("isIDRAC = %v, want %v", got, tt.want)
			}
		})
	}
}
