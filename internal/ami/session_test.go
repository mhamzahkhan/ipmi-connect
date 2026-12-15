package ami

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

func TestLaunchRefusal(t *testing.T) {
	for _, tt := range []struct {
		name     string
		status   int
		allow    string
		recover  bool
		attempts int
	}{
		{"transient 405", 405, "", true, 2},
		{"persistent 405", 405, "HEAD, GET", false, 2},
		{"GET explicitly disallowed", 405, "POST", false, 1},
		{"access denied", 403, "", false, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := launchDocument()
			if err != nil {
				t.Fatal(err)
			}
			var logins, launches, logouts int
			var mu sync.Mutex
			var firstAddr string
			web := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.URL.Path {
				case "/rpc/WEBSES/create.asp":
					logins++
					_, _ = io.WriteString(w, `{'SESSION_COOKIE': 'fake-cookie'}`)
				case "/Java/jviewer.jnlp":
					launches++
					if r.Header.Get("Cookie") != "SessionCookie=fake-cookie" {
						t.Error("did not reuse the login session")
					}
					if r.Method != http.MethodGet {
						t.Error("expected GET")
					}
					if launches == 1 {
						firstAddr = r.RemoteAddr
					} else if firstAddr == r.RemoteAddr {
						t.Error("reused failed connection")
					}
					if launches > 1 && tt.recover {
						_, _ = w.Write(doc)
						return
					}
					if tt.allow != "" {
						w.Header().Set("Allow", tt.allow)
					}
					http.Error(w, "private error body", tt.status)
				case logoutPath:
					logouts++
				default:
					t.Error("unexpected request")
				}
			}))
			s, err := login(t.Context(), Options{Host: strings.TrimPrefix(web.URL, "https://"), TLS: bmc.UnverifiedTLS})
			if s != nil {
				_ = s.logout()
			}
			web.Close()
			if (err == nil) != tt.recover || (err != nil && (!strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", tt.status)) || strings.Contains(err.Error(), "private error body"))) {
				t.Fatalf("unexpected launch result: %v", err)
			}
			if logins != 1 || launches != tt.attempts || logouts != 1 {
				t.Fatalf("login/launch/logout = %d/%d/%d", logins, launches, logouts)
			}
		})
	}
}
