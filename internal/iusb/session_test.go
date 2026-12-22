package iusb

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/vmedia"
)

func TestMediaPortRefused(t *testing.T) {
	for _, tt := range []struct {
		name              string
		advertised, allow bool
		port              string
		hint              bool
	}{
		{"plaintext requires permission", true, false, "5124", true},
		{"plaintext permitted", true, true, "5120", false},
		{"TLS advertised", false, false, "5124", false},
		{"no downgrade on refusal", false, true, "5124", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			attempts := 0
			s := New(t.Context(), Options{Host: "192.0.2.40", PlainAdvertised: tt.advertised, AllowInsecureChannels: tt.allow,
				dial: func(_ context.Context, _, addr string) (net.Conn, error) {
					attempts++
					if addr != "192.0.2.40:"+tt.port {
						t.Errorf("unexpected address %s", addr)
					}
					return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
				},
			}, "fake-token")
			defer func() { _ = s.Close() }()
			_, err := s.Map(t.Context(), mediaImage(t), vmedia.MapOptions{Target: vmedia.TargetCD, Size: 4096})
			if attempts != 1 || !errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(err.Error(), "--allow-insecure-channels") != tt.hint {
				t.Fatalf("attempts=%d, error=%v", attempts, err)
			}
		})
	}
}

func TestAdvertisedMediaPorts(t *testing.T) {
	s := New(t.Context(), Options{
		Host:  "192.0.2.40",
		Ports: Ports{CD: 6124, Floppy: 6126, Removable: 6127},
		dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			return nil, errors.New(addr)
		},
	}, "fake-token")
	defer func() { _ = s.Close() }()
	for target, port := range map[vmedia.Target]string{
		vmedia.TargetCD: "6124", vmedia.TargetFloppy: "6126", vmedia.TargetRemovable: "6127",
	} {
		_, err := s.Map(t.Context(), mediaImage(t), vmedia.MapOptions{Target: target, Size: 4096})
		if err == nil || !strings.HasSuffix(err.Error(), "192.0.2.40:"+port) {
			t.Fatalf("%s: expected port %s, got %v", target, port, err)
		}
	}
}

func TestMediaTransports(t *testing.T) {
	cert := httptest.NewTLSServer(http.NotFoundHandler())
	defer cert.Close()
	pool := x509.NewCertPool()
	pool.AddCert(cert.Certificate())
	for _, tt := range []struct {
		target   vmedia.Target
		tlsPort  int
		tcpPort  int
		endpoint string
	}{
		{vmedia.TargetCD, 5124, 5120, "vmedia-cd"},
		{vmedia.TargetFloppy, 5126, 5122, "vmedia-floppy"},
		{vmedia.TargetRemovable, 5127, 5123, "vmedia-removable"},
	} {
		for _, mode := range []string{"TLS", "plain", "reject"} {
			t.Run(tt.target.String()+"/"+mode, func(t *testing.T) {
				server, client := net.Pipe()
				defer server.Close()
				defer client.Close()
				_ = server.SetDeadline(time.Now().Add(5 * time.Second))
				port := tt.tlsPort
				if mode == "plain" {
					port = tt.tcpPort
				}
				result := make(chan error, 1)
				fakePeer := make(chan net.Conn, 1)
				go func() {
					conn := server
					if mode != "plain" {
						secured := tls.Server(server, cert.TLS.Clone())
						if err := secured.Handshake(); err != nil {
							result <- err
							return
						}
						conn = secured
					}
					result <- acceptMedia(conn, mode == "TLS" && tt.target == vmedia.TargetCD)
					fakePeer <- conn
				}()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				calls := 0
				s := New(ctx, Options{Host: "127.0.0.1", PlainAdvertised: mode == "plain", AllowInsecureChannels: true,
					TLS: func(endpoint string) *tls.Config {
						if endpoint != tt.endpoint || mode == "plain" {
							t.Errorf("unexpected TLS service %q", endpoint)
						}
						if mode == "reject" {
							return &tls.Config{RootCAs: x509.NewCertPool()}
						}
						return &tls.Config{RootCAs: pool}
					},
					dial: func(_ context.Context, _, addr string) (net.Conn, error) {
						calls++
						if addr != fmt.Sprintf("127.0.0.1:%d", port) {
							t.Errorf("wrong port: %s", addr)
						}
						return client, nil
					},
				}, "fake-token")
				defer func() { _ = s.Close() }()
				img := mediaImage(t)
				block := 512
				if tt.target == vmedia.TargetCD {
					block = 2048
				}
				want := bytes.Repeat([]byte{0xa5, 0x5a}, block/2)
				if _, err := img.WriteAt(want, int64(block)); err != nil {
					t.Fatal(err)
				}
				mountCtx, stopMount := context.WithCancel(t.Context())
				disk, err := s.Map(mountCtx, img, vmedia.MapOptions{Target: tt.target, Size: 4096})
				stopMount() // the manager cancels its attach context as soon as Map returns
				if calls != 1 {
					t.Fatalf("transport attempted %d connections", calls)
				}
				if mode == "reject" {
					var unknown x509.UnknownAuthorityError
					if !errors.As(err, &unknown) {
						t.Fatalf("want TLS certificate rejection, got %v", err)
					}
					if <-result == nil {
						t.Fatal("server accepted untrusted TLS")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := <-result; err != nil {
					t.Fatal(err)
				}
				req := scsiRequest(0x28, 1, 1, uint32(block))
				drivePeer := <-fakePeer
				resp := mediaExchange(t, drivePeer, req)
				if len(resp) != 29+block || [4]byte(resp[21:25]) != [4]byte{} || !bytes.Equal(resp[29:], want) {
					t.Fatalf("wrong READ(10) data for block 1, response length %d", len(resp))
				}
				if got := s.Drives(); len(got) != 1 || got[0].Disk != disk || got[0].BytesRead != int64(block) ||
					got[0].ReadOnly != (tt.target == vmedia.TargetCD) {
					t.Fatalf("drive status: %+v", got)
				}
				if tt.target == vmedia.TargetCD {
					if err := s.Unmap(disk); err != nil {
						t.Fatal(err)
					}
					expectDisconnect(t, drivePeer)
				}
				cancel()
				select {
				case <-s.Done():
				case <-time.After(time.Second):
					t.Fatal("media session did not close on cancellation")
				}
				if tt.target != vmedia.TargetCD {
					expectDisconnect(t, drivePeer)
				}
			})
		}
	}
}

func TestMediaWritesAndEject(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("read-only=%t", readOnly), func(t *testing.T) {
			s, peer, img := mapPlain(t, readOnly)
			data := bytes.Repeat([]byte{0x3a}, 512)
			for _, op := range []byte{0x2a, 0xaa} {
				req := scsiRequest(op, 1, 1, 512)
				if op == 0xaa {
					binary.BigEndian.PutUint32(req[15:], 1) // WRITE(12) count
				}
				binary.LittleEndian.PutUint32(req[25:], 512)
				write := append(req, data...)
				want := bytes.Clone(write)
				clear(want[:4])
				clear(want[25:29])
				if readOnly {
					copy(want[21:25], []byte{1, 7, 0x27, 0}) // DATA PROTECT / write protected
				}
				if got := mediaExchange(t, peer, write); !bytes.Equal(got, want) {
					t.Fatalf("WRITE opcode %#x: reply length %d, status %x; want length %d, status %x", op, len(got), got[21:25], len(want), want[21:25])
				}
			}
			if readOnly {
				sense := scsiRequest(0x03, 0, 0, 18)
				sense[13] = 18
				resp := mediaExchange(t, peer, sense)
				if len(resp) != 47 || [4]byte(resp[21:25]) != [4]byte{} || resp[31]&15 != 7 || resp[41] != 0x27 {
					t.Fatalf("write protection sense not returned: %x", resp)
				}
			}
			resp := mediaExchange(t, peer, scsiRequest(0x28, 1, 1, 512))
			want := data
			var written int64 = 1024
			if readOnly {
				want, written = make([]byte, 512), 0
			}
			contents := make([]byte, 512)
			if _, err := img.ReadAt(contents, 512); err != nil || !bytes.Equal(contents, want) ||
				len(resp) != 29+512 || !bytes.Equal(resp[29:], want) || s.Drives()[0].BytesWritten != written {
				t.Fatalf("unexpected image/response or write count (err: %v)", err)
			}
			eject := scsiRequest(0x1b, 0, 0, 0)
			eject[13] = 2
			_ = mediaExchange(t, peer, eject)
			expectDisconnect(t, peer)
			deadline := time.Now().Add(time.Second)
			for len(s.Drives()) != 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if len(s.Drives()) != 0 {
				t.Fatal("drive still present after guest eject")
			}
		})
	}
}

func TestMediaCommandStatus(t *testing.T) {
	_, peer, _ := mapPlain(t, false)
	for _, tt := range []struct {
		name string
		req  []byte
		want [4]byte
	}{
		{"read past end", scsiRequest(0x28, 8, 1, 512), [4]byte{1, 5, 0x21, 0}},
		{"write past end", append(scsiRequest(0x2a, 8, 1, 512), make([]byte, 512)...), [4]byte{1, 5, 0x21, 0}},
		{"unsupported opcode", scsiRequest(0x7f, 0, 0, 0), [4]byte{1, 5, 0x20, 0}},
		{"ready clears reply status", scsiRequest(0, 0, 0, 0), [4]byte{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Status belongs to the target, even if the request contains stale bytes.
			copy(tt.req[21:25], []byte{0xff, 0xff, 0xff, 0xff})
			got := mediaExchange(t, peer, tt.req)
			if len(got) != len(tt.req) || [4]byte(got[21:25]) != tt.want {
				t.Fatalf("reply length %d, status %x; want length %d, status %x", len(got), got[21:25], len(tt.req), tt.want)
			}
		})
	}
}

func TestOversizedMediaReadClosesOnlyDrive(t *testing.T) {
	s, peer, _ := mapPlain(t, false)
	req := scsiRequest(0xa8, 0, 0, 512)
	binary.BigEndian.PutUint32(req[15:], ^uint32(0))
	if _, err := peer.Write(mediaPacket(req)); err != nil {
		t.Fatal(err)
	}
	expectDisconnect(t, peer)
	select {
	case <-s.Done():
		t.Fatal("an oversized request closed the entire media session")
	default:
	}
}

func TestMediaCancelDuringAuth(t *testing.T) {
	peer, client := net.Pipe()
	defer peer.Close()
	defer client.Close()
	_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
	s := New(t.Context(), Options{Host: "127.0.0.1", PlainAdvertised: true, AllowInsecureChannels: true, dial: func(context.Context, string, string) (net.Conn, error) {
		return client, nil
	}}, "fake-token")
	defer func() { _ = s.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	img := mediaImage(t)
	result := make(chan error, 1)
	go func() {
		_, err := s.Map(ctx, img, vmedia.MapOptions{Target: vmedia.TargetCD, Size: 4096})
		result <- err
	}()
	if _, err := io.ReadFull(peer, make([]byte, 160)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled mount, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("mount blocked after cancellation")
	}
	if len(s.Drives()) != 0 {
		t.Fatal("cancelled mount was published")
	}
}

func mediaImage(t *testing.T) *os.File {
	t.Helper()
	img, err := os.Create(filepath.Join(t.TempDir(), "disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = img.Close() })
	if err := img.Truncate(4096); err != nil {
		t.Fatal(err)
	}
	return img
}

func mapPlain(t *testing.T, readOnly bool) (*Session, net.Conn, *os.File) {
	t.Helper()
	peer, client := net.Pipe()
	t.Cleanup(func() { _ = peer.Close(); _ = client.Close() })
	_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
	s := New(t.Context(), Options{Host: "127.0.0.1", PlainAdvertised: true, AllowInsecureChannels: true, dial: func(context.Context, string, string) (net.Conn, error) {
		return client, nil
	}}, "fake-token")
	img := mediaImage(t)
	t.Cleanup(func() { _ = s.Close() })
	result := make(chan error, 1)
	go func() { result <- acceptMedia(peer, false) }()
	if _, err := s.Map(t.Context(), img, vmedia.MapOptions{Target: vmedia.TargetRemovable, Size: 4096, ReadOnly: readOnly}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	return s, peer, img
}

func zeroLengthACK() []byte {
	body := make([]byte, 55)
	body[9], body[30] = 0xf1, 1
	ack := mediaPacket(body)
	ack[10] = 0
	ack[11] += 32
	return ack
}

func TestAuthenticationWithUnsetHeaderLength(t *testing.T) {
	stream := bytes.NewBuffer(zeroLengthACK())
	if err := authenticate(stream, "fake-token"); err != nil {
		t.Fatal(err)
	}
	if stream.Len() != 160 || stream.Bytes()[10] != 32 {
		t.Fatal("expected a full outgoing auth packet with explicit header length")
	}
	for _, offset := range []int{0, 10} {
		ack := zeroLengthACK()
		ack[offset] = 31
		if _, err := readPacket(bytes.NewReader(ack)); err == nil {
			t.Fatalf("accepted malformed header at offset %d", offset)
		}
	}
}

func acceptMedia(conn net.Conn, unsetHeaderLength bool) error {
	var auth [160]byte
	if _, err := io.ReadFull(conn, auth[:]); err != nil {
		return err
	}
	var sum byte
	for _, b := range auth[:32] {
		sum += b
	}
	if sum != 0 || string(auth[:8]) != "IUSB    " || binary.LittleEndian.Uint32(auth[12:]) != 128 ||
		auth[17] != 5 || auth[18] != 1 || auth[19] != 128 || auth[23] != 0 || auth[41] != 0xf2 ||
		!bytes.HasPrefix(auth[63:], []byte("fake-token\x00")) {
		return errors.New("invalid IUSB auth")
	}
	if unsetHeaderLength {
		_, err := conn.Write(zeroLengthACK())
		return err
	}
	ack := make([]byte, 31)
	ack[9], ack[30] = 0xf1, 1
	_, err := conn.Write(mediaPacket(ack))
	return err
}

func mediaPacket(body []byte) []byte {
	out := make([]byte, 32, 32+len(body))
	copy(out, "IUSB    ")
	out[8], out[10], out[17], out[18], out[23] = 1, 32, 5, 1, 2
	binary.LittleEndian.PutUint32(out[12:], uint32(len(body)))
	binary.LittleEndian.PutUint32(out[24:], 41)
	var sum byte
	for _, b := range out {
		sum += b
	}
	out[11] = -sum
	return append(out, body...)
}

func scsiRequest(op byte, lba uint32, blocks uint16, transfer uint32) []byte {
	body := make([]byte, 29)
	binary.LittleEndian.PutUint32(body, transfer)
	body[8], body[9] = 1, op
	binary.BigEndian.PutUint32(body[11:], lba)
	binary.BigEndian.PutUint16(body[16:], blocks)
	return body
}

func mediaExchange(t *testing.T, peer net.Conn, req []byte) []byte {
	t.Helper()
	if _, err := peer.Write(mediaPacket(req)); err != nil {
		t.Fatal(err)
	}
	var hdr [32]byte
	if _, err := io.ReadFull(peer, hdr[:]); err != nil {
		t.Fatal(err)
	}
	size := binary.LittleEndian.Uint32(hdr[12:])
	if size < 29 || size > 1<<18 || hdr[23] != 2 || binary.LittleEndian.Uint32(hdr[24:]) != 41 {
		t.Fatalf("invalid response header %x", hdr)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(peer, body); err != nil {
		t.Fatal(err)
	}
	wantDataIn := size - 29
	if req[9] == 0x2a || req[9] == 0xaa {
		wantDataIn = 0
	}
	if binary.LittleEndian.Uint32(body[25:]) != wantDataIn || binary.LittleEndian.Uint32(body) != wantDataIn ||
		!bytes.Equal(body[4:21], req[4:21]) {
		t.Fatal("IUSB response did not echo the envelope or set the response length")
	}
	return body
}

func expectDisconnect(t *testing.T, peer net.Conn) {
	t.Helper()
	var b [1]byte
	if _, err := peer.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("expected drive socket closed, got %v", err)
	}
}
