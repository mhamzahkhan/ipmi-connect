package ami

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

func powerPacket(op, status uint16, body []byte) []byte {
	raw := fakeIVTP(op, body)
	binary.LittleEndian.PutUint16(raw[6:], status)
	return raw
}

func powerPipe(t *testing.T) (*Client, net.Conn) {
	t.Helper()
	local, peer := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		_ = local.Close()
		_ = peer.Close()
	})
	return &Client{net: local, reader: bufio.NewReader(local), ctx: ctx, cancel: cancel}, peer
}

func TestPowerControlDispatch(t *testing.T) {
	for _, tt := range []struct {
		action bmc.PowerAction
		status byte
	}{
		{bmc.PowerOff, 0},
		{bmc.PowerOn, 1},
		{bmc.PowerCycle, 2},
		{bmc.PowerReset, 3},
	} {
		t.Run(string(tt.action), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, peer := powerPipe(t)
				var console bmc.Console = c
				done := make(chan error, 1)
				go func() { done <- console.PowerControl(tt.action) }()

				if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				var got [8]byte
				if _, err := io.ReadFull(peer, got[:]); err != nil {
					select {
					case dispatchErr := <-done:
						t.Fatalf("no power packet: %v (dispatch: %v)", err, dispatchErr)
					default:
						t.Fatalf("no power packet: %v", err)
					}
				}
				if want := [8]byte{35, 0, 0, 0, 0, 0, tt.status, 0}; got != want {
					t.Fatalf("wire packet = %x, want %x", got, want)
				}
				synctest.Wait()
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatal("dispatch did not return after exactly one packet without a reply")
				}
			})
		})
	}
}

func TestPowerControlRejectsUnsupportedActions(t *testing.T) {
	for _, action := range []bmc.PowerAction{"invalid", bmc.PowerSoftOff} {
		t.Run(string(action), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, _ := powerPipe(t)
				done := make(chan error, 1)
				go func() { done <- c.PowerControl(action) }()
				synctest.Wait()
				select {
				case err := <-done:
					if err == nil {
						t.Fatalf("accepted power action %q", action)
					}
				default:
					t.Fatalf("power action %q attempted to write to the IVTP connection", action)
				}
			})
		})
	}
}

type powerWriteFault struct {
	net.Conn
	err   error
	calls int
}

func (c *powerWriteFault) Write(b []byte) (int, error) {
	c.calls++
	if c.calls > 1 {
		return c.Conn.Write(b)
	}
	n, err := c.Conn.Write(b[:len(b)-1])
	if err != nil {
		return n, err
	}
	return n, c.err
}

func TestPowerControlClosedTransport(t *testing.T) {
	c, peer := powerPipe(t)
	_ = peer.Close()
	if err := c.PowerControl(bmc.PowerReset); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("dispatch returned %v, want closed pipe", err)
	}
}

func TestPowerPartialWriteInvalidatesIVTP(t *testing.T) {
	faultErr := errors.New("injected write fault")
	for _, tt := range []struct {
		name        string
		writeErr    error
		dispatchErr error
	}{
		{"short write", nil, io.ErrShortWrite},
		{"partial write with error", faultErr, faultErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, peer := powerPipe(t)
				fault := &powerWriteFault{Conn: c.net, err: tt.writeErr}
				c.net = fault
				done := make(chan error, 1)
				go func() { done <- c.PowerControl(bmc.PowerReset) }()

				if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				prefix, peerErr := io.ReadAll(peer)
				if want := []byte{35, 0, 0, 0, 0, 0, 3}; !bytes.Equal(prefix, want) {
					t.Fatalf("peer received %x, want only the partial packet %x", prefix, want)
				}
				if err := <-done; !errors.Is(err, tt.dispatchErr) {
					t.Fatalf("dispatch returned %v, want %v", err, tt.dispatchErr)
				}
				if peerErr != nil {
					t.Errorf("connection did not close after partial write: %v", peerErr)
				}

				for _, send := range []struct {
					name string
					fn   func() error
				}{
					{"HID", func() error { return c.SendKeyEvent(true, 4) }},
					{"keepalive", func() error { return c.send(opKeepAlive, nil) }},
					{"power", func() error { return c.PowerControl(bmc.PowerOff) }},
				} {
					if err := send.fn(); !errors.Is(err, context.Canceled) {
						t.Errorf("%s after partial write: got %v, want canceled", send.name, err)
					}
				}
				if fault.calls != 1 {
					t.Fatalf("transport got %d write attempts, want 1", fault.calls)
				}
			})
		})
	}
}

func TestPowerPacketsAreIgnoredBetweenVideoFragments(t *testing.T) {
	c, _ := powerPipe(t)
	c.reader = bufio.NewReader(bytes.NewReader(bytes.Join([][]byte{
		fakeIVTP(25, []byte("\x00\x00first")),
		powerPacket(34, 1, nil),
		powerPacket(36, 0, []byte{1, 2, 3}),
		fakeIVTP(25, []byte("\x01\x80last")),
	}, nil)))
	if frame, err := c.ReadFrame(); err != nil || string(frame) != "firstlast" {
		t.Fatalf("frame = %q, err = %v", frame, err)
	}
	if _, ok := any(c).(bmc.PowerReader); ok {
		t.Fatal("AMI must leave power state to the shared UNKNOWN default")
	}
}
