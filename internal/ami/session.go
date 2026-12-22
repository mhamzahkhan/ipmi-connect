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
	"strconv"
	"strings"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/iusb"
)

const (
	setupTimeout = 15 * time.Second
	webBodyLimit = 1 << 20
	launchPath   = "/Java/jviewer.jnlp"
	logoutPath   = "/rpc/WEBSES/logout.asp"
)

var (
	errLoginRejected = errors.New("AMI web login rejected")
	sessionCookie    = regexp.MustCompile(`'SESSION_COOKIE'\s*:\s*'([^']*)'`)
)

type webSession struct {
	http                 *http.Client
	origin               string
	cookie               string
	token                string
	plainKVM             bool
	plainMediaAdvertised bool
	kvmPort              int
	mediaPorts           iusb.Ports
}

func login(ctx context.Context, o Options) (*webSession, error) {
	var config *tls.Config
	origin := bmc.BaseURL(o.Host)
	if o.UseHTTP && o.AllowInsecureChannels {
		origin = bmc.HTTPBaseURL(o.Host)
	} else if o.TLS != nil {
		config = o.TLS("https")
	}
	s := &webSession{http: bmc.NewHTTPClient(setupTimeout, config), origin: origin}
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
	raw, err = s.request(ctx, http.MethodGet, launchPath+"?"+query.Encode(), nil)
	if err != nil {
		_ = s.logout()
		return nil, bmc.FormatError("AMI console launch", err)
	}
	args, err := parseLaunch(raw)
	if err != nil {
		_ = s.logout()
		return nil, err
	}
	if args.cookie != "" {
		s.cookie = args.cookie
	}
	s.token = args.token
	s.plainKVM = o.AllowInsecureChannels && args.kvm == transportPlain
	s.plainMediaAdvertised = args.media == transportPlain
	if args.kvm != transportPlain || s.plainKVM {
		s.kvmPort = args.kvmPort.port()
	}
	if !s.plainMediaAdvertised || o.AllowInsecureChannels {
		s.mediaPorts = iusb.Ports{
			CD: args.cdPort.port(), Floppy: args.fdPort.port(), Removable: args.hdPort.port(),
		}
	}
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

type transportHint uint8

const (
	transportMissing transportHint = iota
	transportPlain
	transportTLS
)

func (hint *transportHint) record(value string) {
	if *hint == transportMissing && value == "0" {
		*hint = transportPlain
		return
	}
	// Secure, malformed and repeated hints all require TLS.
	*hint = transportTLS
}

type launchArgs struct {
	token, cookie string
	kvm, media    transportHint
	kvmPort       portHint
	cdPort        portHint
	fdPort        portHint
	hdPort        portHint
}

// Zero means absent; negative means invalid or repeated.
type portHint int

func (hint *portHint) record(value string) {
	n, err := strconv.ParseUint(value, 10, 16)
	if *hint != 0 || err != nil || n == 0 {
		*hint = -1
		return
	}
	*hint = portHint(n)
}

func (hint portHint) port() int { return max(0, int(hint)) }

func parseLaunch(raw []byte) (launchArgs, error) {
	var launch struct {
		XMLName xml.Name `xml:"jnlp"`
		Args    []string `xml:"application-desc>argument"`
	}
	if err := xml.Unmarshal(raw, &launch); err != nil {
		return launchArgs{}, errors.New("invalid AMI console launch document")
	}
	var args launchArgs
	for i := 0; i < len(launch.Args); i += 2 {
		var value string
		if i+1 < len(launch.Args) {
			value = strings.TrimSpace(launch.Args[i+1])
		}
		switch strings.TrimSpace(launch.Args[i]) {
		case "-kvmtoken":
			args.token = value
		case "-webcookie":
			args.cookie = value
		case "-kvmsecure":
			args.kvm.record(value)
		case "-vmsecure":
			args.media.record(value)
		case "-kvmport":
			args.kvmPort.record(value)
		case "-cdport":
			args.cdPort.record(value)
		case "-fdport":
			args.fdPort.record(value)
		case "-hdport":
			args.hdPort.record(value)
		}
	}
	if !validSessionValue(args.token, 97) { // must fit both IVTP and IUSB
		return launchArgs{}, errors.New("missing or invalid AMI console token")
	}
	if args.cookie != "" && !validSessionValue(args.cookie, 256) {
		return launchArgs{}, errors.New("invalid AMI console cookie")
	}
	return args, nil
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
