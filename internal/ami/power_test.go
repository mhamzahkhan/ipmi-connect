package ami

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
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
	return &Client{net: local, reader: bufio.NewReader(local), ctx: ctx, cancel: cancel,
		powerRefresh: make(chan struct{}, 1)}, peer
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
					t.Fatalf("command returned without a BMC result: %v", err)
				default:
				}
				powerReadLoop(t, c)
				if _, err := peer.Write(powerPacket(36, 0xab00, []byte{1})); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestPowerControlRejectsUnsupportedActions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := powerPipe(t)
		done := make(chan error, 1)
		go func() { done <- c.PowerControl("invalid") }()
		synctest.Wait()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("accepted invalid power action")
			}
		default:
			t.Fatal("invalid power action attempted to write to IVTP")
		}
	})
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

func powerReadLoop(t *testing.T, c *Client) <-chan []byte {
	t.Helper()
	frames := make(chan []byte, 1)
	go func() {
		defer close(frames)
		for {
			frame, err := c.ReadFrame()
			if err != nil {
				return
			}
			frames <- frame
		}
	}()
	return frames
}

func assertPowerState(t *testing.T, c *Client, want string) {
	t.Helper()
	reader, ok := any(c).(bmc.PowerReader)
	if !ok {
		t.Fatal("AMI console does not expose power state")
	}
	if got, _ := reader.PowerState(); got != want {
		t.Fatalf("power state = %q, want %q", got, want)
	}
}

func assertPowerPacket(t *testing.T, peer net.Conn, opcode, status byte) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var packet [8]byte
	if _, err := io.ReadFull(peer, packet[:]); err != nil {
		t.Fatalf("read opcode %d: %v", opcode, err)
	}
	if want := [8]byte{opcode, 0, 0, 0, 0, 0, status, 0}; packet != want {
		t.Fatalf("packet = %x, want %x", packet, want)
	}
}

func TestPowerStateBetweenVideoFragments(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, peer := powerPipe(t)
		frames := powerReadLoop(t, c)
		assertPowerState(t, c, "UNKNOWN")
		for _, tt := range []struct {
			raw  []byte
			want string
		}{
			{fakeIVTP(25, []byte("\x00\x00first")), "UNKNOWN"},
			{powerPacket(34, 0xab01, []byte{0}), "ON"},
			{powerPacket(36, 0xab00, []byte{0}), "ON"},
			{powerPacket(34, 0xab00, []byte{1}), "OFF"},
			{powerPacket(36, 0xab01, []byte{1}), "OFF"},
			{powerPacket(34, 0xab02, []byte{1}), "UNKNOWN"},
		} {
			if _, err := peer.Write(tt.raw); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			assertPowerState(t, c, tt.want)
		}
		if _, err := peer.Write(fakeIVTP(25, []byte("\x01\x80last"))); err != nil {
			t.Fatal(err)
		}
		if frame := <-frames; string(frame) != "firstlast" {
			t.Fatalf("frame = %q", frame)
		}
		if _, err := peer.Write(powerPacket(34, 1, nil)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		assertPowerState(t, c, "ON")
		_ = peer.Close()
		<-frames
		assertPowerState(t, c, "UNKNOWN")
	})
}

func TestPowerStatusRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, peer := powerPipe(t)
		go c.keepAlive()
		powerReadLoop(t, c)
		assertPowerPacket(t, peer, 34, 0)
		if _, err := peer.Write(powerPacket(34, 1, nil)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		assertPowerState(t, c, "ON")

		done := make(chan error, 1)
		go func() { done <- c.PowerControl(bmc.PowerReset) }()
		assertPowerPacket(t, peer, 35, 3)
		assertPowerPacket(t, peer, 34, 0)
		if _, err := peer.Write(powerPacket(36, 0xab07, []byte{0})); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil || !strings.Contains(err.Error(), "7") {
			t.Fatalf("command result = %v, want BMC failure code 7", err)
		}
		time.Sleep(time.Second)
		assertPowerPacket(t, peer, 34, 0)
		c.cancel()
		assertPowerState(t, c, "UNKNOWN")
	})
}

func TestPowerPollAndStaleness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, peer := powerPipe(t)
		go c.keepAlive()
		powerReadLoop(t, c)
		assertPowerPacket(t, peer, 34, 0)
		if _, err := peer.Write(powerPacket(34, 1, nil)); err != nil {
			t.Fatal(err)
		}
		for _, second := range []int{5, 10, 15, 20, 25, 30} {
			time.Sleep(5 * time.Second)
			if second%15 == 0 {
				// Status and keepalive timers can fire in either order.
				var packets [16]byte
				if _, err := io.ReadFull(peer, packets[:]); err != nil {
					t.Fatal(err)
				}
				a, b := packets[:8], packets[8:]
				if a[0] == 57 {
					a, b = b, a
				}
				if !bytes.Equal(a, []byte{34, 0, 0, 0, 0, 0, 0, 0}) ||
					!bytes.Equal(b, []byte{57, 0, 0, 0, 0, 0, 0, 0}) {
					t.Fatalf("periodic packets = %x", packets)
				}
			} else {
				assertPowerPacket(t, peer, 57, 0)
			}
			if err := peer.SetReadDeadline(time.Time{}); err != nil {
				t.Fatal(err)
			}
			if second == 15 {
				assertPowerState(t, c, "ON")
			}
		}
		assertPowerState(t, c, "UNKNOWN")
	})
}

func TestPowerMissingReplyAndCancellation(t *testing.T) {
	for _, tt := range []struct {
		name string
		want error
	}{
		{"timeout", context.DeadlineExceeded},
		{"canceled", context.Canceled},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, peer := powerPipe(t)
				powerReadLoop(t, c)
				done := make(chan error, 1)
				go func() { done <- c.PowerControl(bmc.PowerReset) }()
				assertPowerPacket(t, peer, 35, 3)
				if tt.want == context.Canceled {
					c.cancel()
				}
				err := <-done
				if !errors.Is(err, tt.want) {
					t.Fatalf("command result = %v, want %v", err, tt.want)
				}
				if tt.want == context.DeadlineExceeded {
					if !strings.Contains(err.Error(), "reconnect") {
						t.Errorf("missing recovery advice after timeout: %v", err)
					}
					go func() { done <- c.PowerControl(bmc.PowerOff) }()
					synctest.Wait()
					select {
					case err := <-done:
						if err == nil || !strings.Contains(err.Error(), "reconnect") {
							t.Fatalf("want reconnect advice while a reply is outstanding, got %v", err)
						}
					default:
						t.Fatal("another command attempted a write while a reply was outstanding")
					}
				}
				if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				var extra [1]byte
				if n, _ := peer.Read(extra[:]); n != 0 {
					t.Fatalf("unexpected command retry: %x", extra)
				}
				if tt.want == context.DeadlineExceeded {
					if _, err := peer.Write(powerPacket(36, 0, nil)); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
					go func() { done <- c.PowerControl(bmc.PowerOff) }()
					assertPowerPacket(t, peer, 35, 0)
					if _, err := peer.Write(powerPacket(36, 0, nil)); err != nil {
						t.Fatal(err)
					}
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				}
			})
		})
	}
}
