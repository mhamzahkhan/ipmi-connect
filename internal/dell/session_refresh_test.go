package dell

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

// fakeAppWeb mimics the AppWeb endpoints used to obtain KVM tokens. When sessionValid is false
// the JNLP request gets the HTML login page, as the real BMC does after its web session expires.
//
// By default it behaves like the C6220: ST1/ST2 are scraped from index.html and viewer.jnlp wants
// ST1 in its query string. With idrac8 set it behaves like iDRAC8 firmware 2.86: the login reply's
// forwardUrl carries the tokens, index.html has none, and viewer.jnlp wants ST1 inside its
// parentheses. Each board answers the other's URL form with a JNLP that has no credentials.
type fakeAppWeb struct {
	sessionValid atomic.Bool
	loginOK      bool
	idrac8       bool
	jnlpStatus   int // non-zero: answer viewer.jnlp with this HTTP status
	logins       atomic.Int32
}

const (
	fakeST1 = "abc123"
	fakeST2 = "def456"
)

func (f *fakeAppWeb) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/login.html" && !f.idrac8:
		reply(w, "<html>login</html>")
	case r.URL.Path == "/data/login":
		f.logins.Add(1)
		if !f.loginOK {
			reply(w, "<root><status>error</status></root>")
			return
		}
		f.sessionValid.Store(true)
		if f.idrac8 {
			reply(w, "<root><status>ok</status><authResult>0</authResult><forwardUrl>index.html?ST1="+fakeST1+",ST2="+fakeST2+"</forwardUrl></root>")
			return
		}
		reply(w, "<root><status>ok</status><authResult>0</authResult><forwardUrl>index.html</forwardUrl></root>")
	case r.URL.Path == "/index.html" && f.idrac8:
		reply(w, "<html>no tokens here</html>")
	case r.URL.Path == "/index.html":
		reply(w, `var CSRF_TOKEN_1 = "ST1" + "=" + "`+fakeST1+`"; var CSRF_TOKEN_2_VALUE = "`+fakeST2+`";`)
	case strings.HasPrefix(r.URL.Path, "/viewer.jnlp("):
		if f.jnlpStatus != 0 {
			w.WriteHeader(f.jnlpStatus)
			return
		}
		if !f.sessionValid.Load() {
			reply(w, "<html><body>Please log in</body></html>")
			return
		}
		if !f.jnlpURLMatchesBoard(r) {
			reply(w, `<jnlp><application-desc><argument>kmport=5900</argument></application-desc></jnlp>`)
			return
		}
		reply(w, `<jnlp><application-desc>
			<argument>user=111</argument><argument>passwd=222</argument>
			<argument>kmport=7578</argument><argument>vport=7578</argument>
		</application-desc></jnlp>`)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeAppWeb) jnlpURLMatchesBoard(r *http.Request) bool {
	if f.idrac8 {
		return strings.HasSuffix(r.URL.Path, "@ST1="+fakeST1+")")
	}
	return r.URL.Query().Get("ST1") == fakeST1
}

func reply(w http.ResponseWriter, body string) {
	_, _ = io.WriteString(w, body)
}

func newFakeAppWebClient(t *testing.T, f *fakeAppWeb) *Client {
	t.Helper()
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	c := NewClient(srv.Listener.Addr().String(), "root", "pw", bmc.UnverifiedTLS)
	c.IsLoggedIn = true
	c.ST1Token = fakeST1
	c.tokensFromLoginReply = f.idrac8
	return c
}

func TestRefreshKVMTokens(t *testing.T) {
	tests := []struct {
		name         string
		sessionValid bool
		loginOK      bool
		wantErr      bool
		wantLogins   int32
	}{
		{name: "valid web session reuses it", sessionValid: true, loginOK: true, wantLogins: 0},
		{name: "expired web session logs in again", sessionValid: false, loginOK: true, wantLogins: 1},
		{name: "rejected re-login is an error", sessionValid: false, loginOK: false, wantErr: true, wantLogins: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAppWeb{loginOK: tt.loginOK}
			f.sessionValid.Store(tt.sessionValid)
			c := newFakeAppWebClient(t, f)

			err := c.RefreshKVMTokens()

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got := f.logins.Load(); got != tt.wantLogins {
				t.Errorf("logins = %d, want %d", got, tt.wantLogins)
			}
			if !tt.wantErr && (c.UserTokenStr != "111" || c.PassTokenStr != "222") {
				t.Errorf("tokens = %q/%q, want 111/222", c.UserTokenStr, c.PassTokenStr)
			}
		})
	}
}

// A failure that is not "the BMC served its login page" (e.g. a 503 or a network blip) must not
// trigger a re-login: the old session is probably alive, and the BMC allows only one.
func TestRefreshKVMTokensDoesNotReloginOnOtherFailures(t *testing.T) {
	f := &fakeAppWeb{loginOK: true, jnlpStatus: http.StatusServiceUnavailable}
	f.sessionValid.Store(true)
	c := newFakeAppWebClient(t, f)

	if err := c.RefreshKVMTokens(); err == nil {
		t.Fatal("want error")
	}
	if got := f.logins.Load(); got != 0 {
		t.Errorf("logins = %d, want 0", got)
	}
	if !c.IsLoggedIn {
		t.Error("IsLoggedIn cleared; KeepAlive would stop refreshing a live session")
	}
}

func TestFetchKVMParametersRejectsPageWithoutTokens(t *testing.T) {
	f := &fakeAppWeb{}
	c := newFakeAppWebClient(t, f) // session invalid: JNLP URL serves the login page

	if err := c.FetchKVMParameters(); err == nil {
		t.Fatal("want error when the BMC returns no KVM tokens")
	}
}

func TestLoginThenFetchKVMParameters(t *testing.T) {
	tests := []struct {
		name   string
		idrac8 bool
	}{
		{name: "C6220: tokens from index.html, ST1 in the query", idrac8: false},
		{name: "iDRAC8: tokens from the login reply, ST1 in the parentheses", idrac8: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAppWeb{loginOK: true, idrac8: tt.idrac8}
			c := newFakeAppWebClient(t, f)
			c.IsLoggedIn, c.ST1Token, c.ST2Token, c.tokensFromLoginReply = false, "", "", false

			if err := c.Login(); err != nil {
				t.Fatalf("Login: %v", err)
			}
			if err := c.FetchKVMParameters(); err != nil {
				t.Fatalf("FetchKVMParameters: %v", err)
			}

			if c.ST1Token != fakeST1 || c.ST2Token != fakeST2 {
				t.Errorf("ST1/ST2 = %q/%q, want %s/%s", c.ST1Token, c.ST2Token, fakeST1, fakeST2)
			}
			if c.UserTokenStr != "111" || c.PassTokenStr != "222" {
				t.Errorf("KVM tokens = %q/%q, want 111/222", c.UserTokenStr, c.PassTokenStr)
			}
		})
	}
}
