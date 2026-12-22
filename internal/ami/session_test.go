package ami

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

func TestHTTPRequiresInsecureChannels(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("sent a plaintext request without permission")
	}))
	defer web.Close()
	_, err := login(t.Context(), Options{Host: web.Listener.Addr().String(), UseHTTP: true})
	if err == nil {
		t.Fatal("accepted HTTP without permission")
	}
}

func TestLaunchRefusal(t *testing.T) {
	var launches, logouts int
	var mu sync.Mutex
	web := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/rpc/WEBSES/create.asp":
			_, _ = io.WriteString(w, `{'SESSION_COOKIE': 'fake-cookie'}`)
		case launchPath:
			launches++
			http.Error(w, "private error body", http.StatusMethodNotAllowed)
		case logoutPath:
			logouts++
			if r.Header.Get("Cookie") != "SessionCookie=fake-cookie" {
				t.Error("logout did not use the authenticated session")
			}
		default:
			t.Error("unexpected request")
		}
	}))
	s, err := login(t.Context(), Options{Host: strings.TrimPrefix(web.URL, "https://"), TLS: bmc.UnverifiedTLS})
	web.Close()
	if s != nil || err == nil || !strings.Contains(err.Error(), "HTTP 405") || strings.Contains(err.Error(), "private error body") {
		t.Fatalf("unexpected launch result: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if launches != 1 || logouts != 1 {
		t.Fatalf("launch/logout = %d/%d", launches, logouts)
	}
}
