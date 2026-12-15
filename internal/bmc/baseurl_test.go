package bmc

import "testing"

func TestBaseURL(t *testing.T) {
	tests := []struct {
		host, want string
	}{
		{"192.0.2.10", "https://192.0.2.10"},
		{"bmc.example", "https://bmc.example"},
		{"2001:db8::10", "https://[2001:db8::10]"},
		{"[2001:db8::10]", "https://[2001:db8::10]"},
		{"fe80::1%en0", "https://[fe80::1%25en0]"},
		{"192.0.2.10:8443", "https://192.0.2.10:8443"},
		{"[2001:db8::10]:8443", "https://[2001:db8::10]:8443"},
	}
	for _, tt := range tests {
		if got := BaseURL(tt.host); got != tt.want {
			t.Errorf("BaseURL(%q) = %q, want %q", tt.host, got, tt.want)
		}
	}
}

func TestHTTPBaseURL(t *testing.T) {
	for host, want := range map[string]string{
		"192.0.2.10":          "http://192.0.2.10",
		"192.0.2.10:8080":     "http://192.0.2.10:8080",
		"2001:db8::10":        "http://[2001:db8::10]",
		"[2001:db8::10]":      "http://[2001:db8::10]",
		"fe80::1%en0":         "http://[fe80::1%25en0]",
		"[2001:db8::10]:8080": "http://[2001:db8::10]:8080",
	} {
		if got := HTTPBaseURL(host); got != want {
			t.Errorf("HTTPBaseURL(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestHostName(t *testing.T) {
	tests := []struct {
		host, want string
	}{
		{"192.0.2.10", "192.0.2.10"},
		{"192.0.2.10:6443", "192.0.2.10"},
		{"bmc.example", "bmc.example"},
		{"bmc.example:6443", "bmc.example"},
		{"2001:db8::10", "2001:db8::10"},
		{"[2001:db8::10]", "2001:db8::10"},
		{"[2001:db8::10]:6443", "2001:db8::10"},
	}
	for _, tt := range tests {
		if got := HostName(tt.host); got != tt.want {
			t.Errorf("HostName(%q) = %q, want %q", tt.host, got, tt.want)
		}
	}
}
