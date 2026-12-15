package ami

import (
	"context"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

const (
	setupTimeout = 15 * time.Second
	webBodyLimit = 1 << 20
	logoutPath   = "/rpc/WEBSES/logout.asp"
)

var (
	errLoginRejected = errors.New("AMI web login rejected")
	sessionCookie    = regexp.MustCompile(`'SESSION_COOKIE'\s*:\s*'([^']*)'`)
)

type webSession struct {
	http   *http.Client
	origin string
	cookie string
	token  string
}

func login(ctx context.Context, o Options) (*webSession, error) {
	var config *tls.Config
	if o.TLS != nil {
		config = o.TLS("https")
	}
	s := &webSession{http: bmc.NewHTTPClient(setupTimeout, config), origin: bmc.BaseURL(o.Host)}
	// A management endpoint must not redirect credentials or the session cookie.
	s.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	form := url.Values{"WEBVAR_USERNAME": {o.User}, "WEBVAR_PASSWORD": {o.Password}}
	raw, err := s.request(ctx, http.MethodPost, "/rpc/WEBSES/create.asp", strings.NewReader(form.Encode()))
	if err != nil {
		s.http.CloseIdleConnections()
		return nil, bmc.FormatError("AMI web login", err)
	}
	s.cookie = parseSessionCookie(raw)
	if s.cookie == "" {
		s.http.CloseIdleConnections()
		return nil, errLoginRejected
	}

	query := url.Values{"EXTRNIP": {bmc.HostName(o.Host)}, "JNLPSTR": {"JViewer"}}
	raw, err = s.request(ctx, http.MethodGet, "/Java/jviewer.jnlp?"+query.Encode(), nil)
	if err != nil {
		_ = s.logout()
		return nil, bmc.FormatError("AMI console launch", err)
	}
	token, cookie, err := parseLaunch(raw)
	if err != nil {
		_ = s.logout()
		return nil, err
	}
	if cookie != "" {
		s.cookie = cookie
	}
	s.token = token
	return s, nil
}

func parseSessionCookie(raw []byte) string {
	found := sessionCookie.FindSubmatch(raw)
	if len(found) == 2 && validSessionValue(string(found[1]), 256) {
		return string(found[1])
	}
	return ""
}

func validSessionValue(s string, maxLen int) bool {
	if len(s) == 0 || len(s) > maxLen {
		return false
	}
	for _, c := range s {
		if c < '!' || c > '~' || c == ';' || c == ',' || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func parseLaunch(raw []byte) (token, cookie string, err error) {
	var launch struct {
		XMLName xml.Name `xml:"jnlp"`
		Args    []string `xml:"application-desc>argument"`
	}
	if err := xml.Unmarshal(raw, &launch); err != nil {
		return "", "", errors.New("invalid AMI console launch document")
	}
	for i := 0; i+1 < len(launch.Args); i += 2 {
		switch strings.TrimSpace(launch.Args[i]) {
		case "-kvmtoken":
			token = strings.TrimSpace(launch.Args[i+1])
		case "-webcookie":
			cookie = strings.TrimSpace(launch.Args[i+1])
		}
	}
	if !validSessionValue(token, 97) { // must fit both IVTP and IUSB
		return "", "", errors.New("missing or invalid AMI console token")
	}
	if cookie != "" && !validSessionValue(cookie, 256) {
		return "", "", errors.New("invalid AMI console cookie")
	}
	return token, cookie, nil
}

func (s *webSession) request(ctx context.Context, method, path string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.origin+path, body)
	if err != nil {
		return nil, err
	}
	if s.cookie != "" {
		req.AddCookie(&http.Cookie{Name: "SessionCookie", Value: s.cookie})
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, webBodyLimit+1))
	if err == nil && len(raw) > webBodyLimit {
		err = errors.New("AMI web reply exceeds size limit")
	}
	return raw, err
}

func (s *webSession) logout() error {
	defer s.http.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := s.request(ctx, http.MethodGet, logoutPath, nil)
	if err != nil {
		return bmc.FormatError("AMI logout", err)
	}
	return nil
}
