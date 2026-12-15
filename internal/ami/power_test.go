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
		{bmc.PowerSoftOff, 5},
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
				checkPowerState(t, c, bmc.PowerStateUnknown)
			})
		})
	}
}

func TestPowerControlRejectsUnknown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := powerPipe(t)
		done := make(chan error, 1)
		go func() { done <- c.PowerControl("invalid") }()
		synctest.Wait()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("accepted unknown action")
			}
		default:
			t.Fatal("unknown action attempted to write to the IVTP connection")
		}
	})
}

type powerWriteFault struct {
	net.Conn
	calls int
}

func (c *powerWriteFault) Write(b []byte) (int, error) {
	c.calls++
	return len(b) - 1, nil
}

func TestPowerControlWriteErrors(t *testing.T) {
	t.Run("closed transport", func(t *testing.T) {
		c, peer := powerPipe(t)
		_ = peer.Close()
		if err := c.PowerControl(bmc.PowerReset); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("dispatch returned %v, want closed pipe", err)
		}
	})
	t.Run("short write is not retried", func(t *testing.T) {
		c, _ := powerPipe(t)
		fault := &powerWriteFault{Conn: c.net}
		c.net = fault
		if err := c.PowerControl(bmc.PowerReset); !errors.Is(err, io.ErrShortWrite) || fault.calls != 1 {
			t.Fatalf("dispatch returned %v after %d writes, want short write and one attempt", err, fault.calls)
		}
	})
}

func checkPowerState(t *testing.T, c *Client, want string) {
	t.Helper()
	reader, ok := any(c).(bmc.PowerReader)
	if !ok {
		t.Fatal("AMI console does not implement bmc.PowerReader")
	}
	if got, err := reader.PowerState(); got != want || err != nil {
		t.Fatalf("PowerState = %q, %v; want %q", got, err, want)
	}
}

func TestPowerStatePacketsWithoutVideo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, peer := powerPipe(t)
		checkPowerState(t, c, bmc.PowerStateUnknown)
		done := make(chan error, 1)
		go func() { _, err := c.ReadFrame(); done <- err }()
		for _, tt := range []struct {
			op, status uint16
			body       []byte
			want       string
		}{
			{34, 1, nil, bmc.PowerStateOn},
			{36, 0, []byte{1, 0}, bmc.PowerStateOn},
			{36, 5, nil, bmc.PowerStateOn},
			{34, 0, nil, bmc.PowerStateOff},
			{34, 256, nil, bmc.PowerStateUnknown},
			{34, 1, nil, bmc.PowerStateOn},
			{34, 0, []byte{1}, bmc.PowerStateUnknown},
			{34, 0, nil, bmc.PowerStateOff},
		} {
			if _, err := peer.Write(powerPacket(tt.op, tt.status, tt.body)); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			select {
			case err := <-done:
				t.Fatalf("power packet ended the stream: %v", err)
			default:
			}
			checkPowerState(t, c, tt.want)
		}
		_ = peer.Close()
		if err := <-done; !errors.Is(err, io.EOF) {
			t.Fatalf("stream ended with %v, want EOF", err)
		}
		checkPowerState(t, c, bmc.PowerStateUnknown)
	})
}

func TestPowerStateCleanup(t *testing.T) {
	for _, reason := range []string{"canceled", "stopped", "truncated power packet"} {
		t.Run(reason, func(t *testing.T) {
			raw := append(powerPacket(34, 1, nil), fakeIVTP(25, []byte("\x00\x80frame"))...)
			switch reason {
			case "stopped":
				raw = append(raw, powerPacket(8, 0, nil)...)
			case "truncated power packet":
				raw = append(raw, powerPacket(34, 0, []byte{1})[:8]...)
			}
			c, _ := powerPipe(t)
			c.reader = bufio.NewReader(bytes.NewReader(raw))
			if frame, err := c.ReadFrame(); err != nil || string(frame) != "frame" {
				t.Fatalf("frame = %q, err = %v", frame, err)
			}
			checkPowerState(t, c, bmc.PowerStateOn)

			if reason == "canceled" {
				c.cancel()
			} else if _, err := c.ReadFrame(); err == nil {
				t.Fatalf("expected stream error: %s", reason)
			}
			checkPowerState(t, c, bmc.PowerStateUnknown)
			if err := c.PowerControl(bmc.PowerOn); !errors.Is(err, context.Canceled) {
				t.Fatalf("dispatch after disconnect returned %v, want canceled", err)
			}
		})
	}
}
