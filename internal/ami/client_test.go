package ami

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/iusb"
)

func launchDocument(args ...string) ([]byte, error) {
	return xml.Marshal(struct {
		XMLName xml.Name `xml:"jnlp"`
		Args    []string `xml:"application-desc>argument"`
	}{Args: append([]string{"-kvmtoken", "fake-token", "-webcookie", "fake-launch-cookie"}, args...)})
}

func testWeb(t *testing.T, plain, reject bool, launchArgs ...string) (*httptest.Server, chan struct{}) {
	t.Helper()
	document, err := launchDocument(launchArgs...)
	if err != nil {
		t.Fatal(err)
	}
	logout := make(chan struct{}, 1)
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.TLS == nil) != plain {
			t.Errorf("unexpected transport on %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/rpc/WEBSES/create.asp":
			if r.Method != "POST" || r.FormValue("WEBVAR_USERNAME") != "test-user" ||
				r.FormValue("WEBVAR_PASSWORD") != "test-only" {
				t.Error("unexpected login request")
			}
			if reject {
				_, _ = io.WriteString(w, `{'SESSION_COOKIE': ''}`)
			} else {
				_, _ = io.WriteString(w, `{'SESSION_COOKIE': 'fake-cookie'}`)
			}
		case "/Java/jviewer.jnlp":
			if r.Header.Get("Cookie") != "SessionCookie=fake-cookie" || r.URL.Query().Get("JNLPSTR") != "JViewer" {
				t.Error("unexpected launch request")
			}
			_, _ = w.Write(document)
		case "/rpc/WEBSES/logout.asp":
			if r.Header.Get("Cookie") != "SessionCookie=fake-launch-cookie" {
				t.Error("unexpected logout cookie")
			}
			logout <- struct{}{}
		default:
			http.NotFound(w, r)
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	if plain {
		s.Start()
	} else {
		s.StartTLS()
	}
	t.Cleanup(s.Close)
	return s, logout
}

func TestLoginRejected(t *testing.T) {
	web, _ := testWeb(t, false, true)
	host, _ := url.Parse(web.URL)
	pool := x509.NewCertPool()
	pool.AddCert(web.Certificate())
	_, err := Dial(t.Context(), Options{Host: host.Host, User: "test-user", Password: "test-only",
		TLS: func(string) *tls.Config { return &tls.Config{RootCAs: pool} },
		dial: func(context.Context, string, string) (net.Conn, error) {
			t.Error("KVM dialed after login rejection")
			return nil, errors.New("unexpected dial")
		}})
	if !errors.Is(err, errLoginRejected) {
		t.Fatalf("want login rejection, got %v", err)
	}
}

func TestWebCertificateRejectedBeforeLogin(t *testing.T) {
	web, _ := testWeb(t, false, false)
	host, _ := url.Parse(web.URL)
	_, err := Dial(t.Context(), Options{Host: host.Host, User: "test-user", Password: "test-only",
		AllowInsecureChannels: true,
		TLS:                   func(string) *tls.Config { return &tls.Config{RootCAs: x509.NewCertPool()} },
		dial: func(context.Context, string, string) (net.Conn, error) {
			t.Error("KVM dialed without authenticated HTTPS")
			return nil, errors.New("unexpected dial")
		}})
	var unknown x509.UnknownAuthorityError
	if !errors.As(err, &unknown) {
		t.Fatalf("want HTTPS certificate rejection, got %v", err)
	}
}

func TestKVMTransports(t *testing.T) {
	// Reuse a fake certificate for IVTP even when the web server is HTTP.
	secured := httptest.NewTLSServer(nil)
	t.Cleanup(secured.Close)
	pool := x509.NewCertPool()
	pool.AddCert(secured.Certificate())
	for _, tt := range []struct {
		name                              string
		hints                             []string
		httpWeb                           bool
		allow, deny, plainKVM, plainMedia bool
		port                              string
		mediaPorts                        iusb.Ports
	}{
		{name: "TLS TLS", hints: []string{"-kvmsecure", "1", "-vmsecure", "1", "-kvmport", "8582", "-cdport", "6124", "-fdport", "6126", "-hdport", "6127", "-cdnum", "4", "-fdnum", "4", "-hdnum", "4"},
			port: "8582", mediaPorts: iusb.Ports{CD: 6124, Floppy: 6126, Removable: 6127}},
		{name: "TLS plaintext", hints: []string{"-kvmsecure", "1", "-vmsecure", "0", "-cdport", "6120"},
			allow: true, plainMedia: true, port: "7582", mediaPorts: iusb.Ports{CD: 6120}},
		{name: "HTTP fallback keeps advertised TLS", hints: []string{"-kvmsecure", "1", "-vmsecure", "1", "-cdport", "6124"},
			httpWeb: true, allow: true, port: "7582", mediaPorts: iusb.Ports{CD: 6124}},
		{name: "HTTP and plaintext channels", hints: []string{"-kvmsecure", "0", "-vmsecure", "0"},
			httpWeb: true, allow: true, plainKVM: true, plainMedia: true, port: "7578"},
		{name: "plaintext TLS", hints: []string{"-kvmsecure", "0", "-vmsecure", "1", "-kvmport", "8578"}, allow: true, plainKVM: true, port: "8578"},
		{name: "plaintext plaintext", hints: []string{"-kvmsecure", "0", "-vmsecure", "0"}, allow: true, plainKVM: true, plainMedia: true, port: "7578"},
		{name: "plaintext permission required", hints: []string{"-kvmsecure", "0", "-vmsecure", "0", "-kvmport", "8578", "-cdport", "6120"}, plainMedia: true, port: "7582"},
		{name: "missing hints", allow: true, port: "7582"},
		{name: "malformed hints", hints: []string{"-kvmsecure", "00", "-vmsecure", "false"}, allow: true, port: "7582"},
		{name: "duplicate hints", hints: []string{"-kvmsecure", "1", "-kvmsecure", "0", "-vmsecure", "0", "-vmsecure"}, allow: true, port: "7582"},
		{name: "invalid port", hints: []string{"-kvmport", "65536"}, port: "7582"},
		{name: "duplicate port", hints: []string{"-kvmport", "0", "-kvmport", "8582"}, port: "7582"},
		{name: "untrusted TLS", hints: []string{"-kvmsecure", "1", "-vmsecure", "0"}, allow: true, deny: true, port: "7582"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			web, logout := testWeb(t, tt.httpWeb, false, tt.hints...)
			host, _ := url.Parse(web.URL)
			server, client := net.Pipe()
			t.Cleanup(func() { _ = server.Close(); _ = client.Close() })
			_ = server.SetDeadline(time.Now().Add(5 * time.Second))
			result := make(chan error, 1)
			go func() {
				conn := server
				if !tt.plainKVM {
					tlsConn := tls.Server(server, secured.TLS.Clone())
					if err := tlsConn.Handshake(); err != nil {
						result <- err
						return
					}
					conn = tlsConn
				}
				result <- exerciseKVM(conn)
			}()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var endpoints []string
			calls := 0
			c, err := Dial(ctx, Options{Host: host.Host, User: "test-user", Password: "test-only",
				UseHTTP: tt.httpWeb, AllowInsecureChannels: tt.allow,
				TLS: func(endpoint string) *tls.Config {
					endpoints = append(endpoints, endpoint)
					if endpoint == "kvm" && tt.deny {
						return &tls.Config{RootCAs: x509.NewCertPool()}
					}
					return &tls.Config{RootCAs: pool}
				},
				dial: func(_ context.Context, _, addr string) (net.Conn, error) {
					calls++
					if addr != net.JoinHostPort(host.Hostname(), tt.port) {
						t.Errorf("unexpected KVM address %s", addr)
					}
					return client, nil
				}})
			var wantEndpoints []string
			if !tt.httpWeb {
				wantEndpoints = append(wantEndpoints, "https")
			}
			if !tt.plainKVM {
				wantEndpoints = append(wantEndpoints, "kvm")
			}
			if calls != 1 || !slices.Equal(endpoints, wantEndpoints) {
				t.Fatalf("dial calls = %d, TLS endpoints = %v", calls, endpoints)
			}
			if tt.deny {
				var unknown x509.UnknownAuthorityError
				if !errors.As(err, &unknown) {
					t.Fatalf("want TLS certificate rejection, got %v", err)
				}
				if <-result == nil {
					t.Fatal("server accepted untrusted TLS")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = c.Close() }()
				if got := c.MediaPlaintextAdvertised(); got != tt.plainMedia {
					t.Fatalf("advertised media plaintext = %t, want %t", got, tt.plainMedia)
				}
				if got := c.MediaPorts(); got != tt.mediaPorts {
					t.Fatalf("media ports = %+v, want %+v", got, tt.mediaPorts)
				}
				frame, err := c.ReadFrame()
				if err != nil || string(frame) != "firstlast" {
					t.Fatalf("frame = %q, err = %v", frame, err)
				}
				c.SetFrameSize(800, 600)
				for _, key := range []struct {
					down  bool
					usage uint16
				}{{true, 0xe0}, {true, 0xe2}, {true, 0x4c}, {true, 0x04}, {false, 0x4c}, {false, 0x04}} {
					if err := c.SendKeyEvent(key.down, key.usage); err != nil {
						select {
						case fakeErr := <-result:
							t.Fatalf("HID write: %v (fake reported: %v)", err, fakeErr)
						default:
							t.Fatal(err)
						}
					}
				}
				if err := c.SendPointerEvent(2, 400, 900); err != nil {
					t.Fatal(err)
				}
				if err := c.RequestFrameRefresh(); err != nil {
					t.Fatal(err)
				}
				if err := <-result; err != nil {
					t.Fatal(err)
				}
				blocked := make(chan error, 1)
				go func() { _, err := c.ReadFrame(); blocked <- err }()
				cancel()
				select {
				case err := <-blocked:
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("read returned %v", err)
					}
				case <-time.After(time.Second):
					t.Fatal("read blocked after cancellation")
				}
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-logout:
			case <-time.After(time.Second):
				t.Fatal("web session was not logged out")
			}
		})
	}
}

func fakeIVTP(op uint16, body []byte) []byte {
	out := make([]byte, 8, 8+len(body))
	binary.LittleEndian.PutUint16(out, op)
	binary.LittleEndian.PutUint32(out[2:], uint32(len(body)))
	return append(out, body...)
}

func exerciseKVM(conn net.Conn) error {
	if _, err := conn.Write(fakeIVTP(23, []byte{0})); err != nil {
		return err
	}
	for _, want := range []struct {
		op   uint16
		size int
	}{{58, 0}, {18, 373}, {6, 0}, {34, 0}, {1, 41}, {1, 41}, {1, 41}, {1, 41}, {1, 41}, {1, 41}, {1, 39}, {5, 0}} {
		b := make([]byte, 8+want.size)
		if _, err := io.ReadFull(conn, b); err != nil {
			return err
		}
		if binary.LittleEndian.Uint16(b) != want.op || binary.LittleEndian.Uint32(b[2:]) != uint32(want.size) {
			return fmt.Errorf("wrong IVTP header for opcode %d: %x", want.op, b[:8])
		}
		switch want.op {
		case 18:
			if !bytes.HasPrefix(b[9:138], []byte("fake-token\x00")) ||
				!bytes.HasPrefix(b[203:332], []byte("test-user\x00")) {
				return errors.New("validate missing token or username")
			}
			if _, err := conn.Write(fakeIVTP(19, []byte{1})); err != nil {
				return err
			}
		case 34:
			if b[6] != 0 || b[7] != 0 {
				return fmt.Errorf("invalid power status request: %x", b)
			}
			for _, fragment := range []string{"\x01\x80orphan", "\x00\x00bad", "\x02\x80gap", "\x00\x00first", "\x01\x80last"} {
				if _, err := conn.Write(fakeIVTP(25, []byte(fragment))); err != nil {
					return err
				}
			}
		case 1:
			var sum byte
			for _, v := range b[8:40] {
				sum += v
			}
			if string(b[8:16]) != "IUSB    " || sum != 0 {
				return errors.New("invalid IUSB HID header")
			}
			switch seq := binary.LittleEndian.Uint32(b[32:]); seq {
			case 0, 1, 2, 3, 4, 5:
				mods := []byte{1, 5, 5, 5, 5, 5}
				first := []byte{0, 0, 0x4c, 0x4c, 0x04, 0}
				second := []byte{0, 0, 0, 0x04, 0, 0}
				if want.size != 41 || !bytes.Equal(b[40:], []byte{8, mods[seq], 0, first[seq], second[seq], 0, 0, 0, 0}) {
					return fmt.Errorf("invalid keyboard report %d: %x", seq, b[40:])
				}
			case 6:
				if !bytes.Equal(b[40:], []byte{6, 4, 0, 0x40, 0xff, 0x7f, 0}) {
					return fmt.Errorf("invalid pointer report: %x", b[40:])
				}
			default:
				return fmt.Errorf("unexpected HID sequence %d", seq)
			}
		}
	}
	return nil
}

func FuzzIVTP(f *testing.F) {
	f.Add(fakeIVTP(25, []byte("\x00\x80frame")))
	f.Add([]byte{25, 0, 255, 255, 255, 255, 0, 0})
	f.Add(append(powerPacket(34, 1, nil), fakeIVTP(25, []byte("\x00\x80frame"))...))
	f.Add(powerPacket(34, 0, []byte{1}))
	f.Add(powerPacket(36, 0xffff, []byte{0, 1}))
	f.Add(powerPacket(34, 0xab01, []byte{0}))
	f.Add(powerPacket(36, 0xab00, []byte{1}))
	f.Fuzz(func(t *testing.T, raw []byte) {
		c := &Client{ctx: t.Context(), powerReply: make(chan byte, 1)}
		frame, err := readFrame(bytes.NewReader(raw), c.handlePowerPacket)
		if err == nil && (len(frame) == 0 || len(frame) > maxFrameBytes) {
			t.Fatalf("invalid frame size %d", len(frame))
		}
	})
}

func FuzzWebSession(f *testing.F) {
	f.Add([]byte(`{'SESSION_COOKIE': 'fake-cookie'}`))
	f.Add([]byte(`<jnlp><application-desc><argument>-kvmtoken</argument><argument>fake-token</argument></application-desc></jnlp>`))
	doc, err := launchDocument("-kvmport", "8582", "-cdport", "6124", "-fdport", "65536", "-hdport", "6127", "-hdport", "5127")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(doc)
	f.Fuzz(func(t *testing.T, raw []byte) {
		if got := parseSessionCookie(raw); got != "" && !validSessionValue(got, 256) {
			t.Fatal("returned an invalid cookie")
		}
		args, err := parseLaunch(raw)
		if err == nil && (!validSessionValue(args.token, 97) || (args.cookie != "" && !validSessionValue(args.cookie, 256))) {
			t.Fatal("returned invalid launch arguments")
		}
		for _, hint := range []portHint{args.kvmPort, args.cdPort, args.fdPort, args.hdPort} {
			if port := hint.port(); port < 0 || port > 65535 {
				t.Fatalf("invalid port %d", port)
			}
		}
	})
}

func FuzzLaunchTransport(f *testing.F) {
	f.Add("1", "0", true, true, false)
	f.Add("0", "1", true, true, false)
	f.Add("0", "0", true, true, true)
	f.Add("bad", "", true, false, false)
	f.Add("0\xff", "\v\v0 ", true, true, false)
	f.Fuzz(func(t *testing.T, kvm, media string, kvmPresent, mediaPresent, duplicateKVM bool) {
		var args []string
		if kvmPresent {
			args = append(args, "-kvmsecure", kvm)
			if duplicateKVM {
				args = append(args, "-kvmsecure", "0")
			}
		}
		if mediaPresent {
			args = append(args, "-vmsecure", media)
		}
		raw, err := launchDocument(args...)
		if err != nil {
			t.Fatal(err)
		}
		got, err := parseLaunch(raw)
		if err != nil {
			t.Fatal(err)
		}
		plain := func(v string) bool {
			// xml.Marshal replaces forbidden control characters even if
			// Go's TrimSpace would otherwise ignore them.
			return strings.TrimSpace(v) == "0" && !strings.ContainsAny(v, "\v\f")
		}
		if (got.kvm == transportPlain) != (kvmPresent && !duplicateKVM && plain(kvm)) ||
			(got.media == transportPlain) != (mediaPresent && plain(media)) {
			t.Fatalf("unexpected plaintext hints: KVM=%v media=%v", got.kvm, got.media)
		}
	})
}
