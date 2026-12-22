// Package ami implements the IVTP console used by compatible AMI MegaRAC firmware.
package ami

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/iusb"
)

const (
	PortTLS     = 7582
	portPlain   = 7578
	ioTimeout   = 5 * time.Second
	keepAliveAt = 5 * time.Second
)

type Options struct {
	Host, User, Password string
	TLS                  bmc.TLSPolicy
	// UseHTTP selects the web fallback after the HTTPS probe failed.
	// It requires AllowInsecureChannels and sends credentials in plaintext.
	UseHTTP bool
	// AllowInsecureChannels permits plaintext KVM and media only when
	// indicated by the launch document.
	AllowInsecureChannels bool
	dial                  func(context.Context, string, string) (net.Conn, error)
}

type Client struct {
	net    net.Conn
	reader *bufio.Reader
	web    *webSession
	ctx    context.Context
	cancel context.CancelFunc

	closeOnce sync.Once
	closeErr  error
	readMu    sync.Mutex
	writeMu   sync.Mutex // writes and HID state
	modifiers byte
	keys      [6]byte
	sequence  uint32
	width     int
	height    int

	powerMu      sync.Mutex
	powerStatus  byte
	powerSeen    time.Time
	powerReply   chan byte
	powerRefresh chan struct{}
}

var _ bmc.Console = (*Client)(nil)

// Dial allocates a web session and starts the IVTP console. Cancelling ctx
// interrupts the socket; call Close to release the web session.
func Dial(ctx context.Context, o Options) (*Client, error) {
	if len(o.User) > 129 || strings.ContainsRune(o.User, 0) {
		return nil, errors.New("AMI username does not fit the IVTP validate packet")
	}
	setup, stop := context.WithTimeout(ctx, setupTimeout)
	defer stop()
	web, err := login(setup, o)
	if err != nil {
		return nil, err
	}
	port := web.kvmPort
	if port == 0 {
		port = PortTLS
		if web.plainKVM {
			port = portPlain
		}
	}
	dialer := bmc.ChannelDialer{TLS: o.TLS, Plain: web.plainKVM, DialContext: o.dial}
	conn, err := dialer.Dial(setup, o.Host, port, "kvm")
	if err != nil {
		_ = web.logout()
		return nil, fmt.Errorf("AMI KVM transport: %w", err)
	}
	life, cancel := context.WithCancel(ctx)
	c := &Client{
		net: conn, reader: bufio.NewReader(conn), web: web, ctx: life, cancel: cancel,
		width: 1024, height: 768, powerRefresh: make(chan struct{}, 1),
	}
	stopSetup := context.AfterFunc(setup, func() { _ = bmc.CloseChannel(conn) })
	err = c.handshake(o.User)
	if !stopSetup() && err == nil {
		err = setup.Err()
	}
	if err != nil {
		_ = c.Close()
		if setup.Err() != nil {
			err = setup.Err()
		}
		return nil, fmt.Errorf("AMI IVTP handshake: %w", err)
	}
	go c.keepAlive()
	return c, nil
}

func (c *Client) handshake(user string) error {
	accepted := false
	for {
		op, status, size, err := readHeader(c.reader)
		if err != nil {
			return err
		}
		switch op {
		case opAccepted:
			if err := discard(c.reader, size); err != nil {
				return err
			}
			if accepted {
				return errors.New("duplicate IVTP session acceptance")
			}
			accepted = true
			if err := c.send(opConnectionComplete, nil); err != nil {
				return err
			}
			var body [373]byte
			ip, mac := localAddress(c.net)
			copy(body[1:130], c.web.token)
			copy(body[130:195], ip)
			copy(body[195:324], user)
			copy(body[324:], mac)
			if err := c.send(opValidate, body[:]); err != nil {
				return err
			}
		case opValidated:
			if !accepted || size < 1 {
				return errors.New("unexpected IVTP validation reply")
			}
			code, err := c.reader.ReadByte()
			if err != nil {
				return err
			}
			if code != 1 {
				return fmt.Errorf("BMC rejected IVTP validation (code %d)", code)
			}
			if err := discard(c.reader, size-1); err != nil {
				return err
			}
			return c.send(opResume, nil)
		case opStop:
			return fmt.Errorf("BMC refused IVTP session (status %d)", status)
		default:
			if err := discard(c.reader, size); err != nil {
				return err
			}
		}
	}
}

// localAddress fills the optional client address fields with the interface
// actually used to reach the BMC, when it has a link-layer address.
func localAddress(conn net.Conn) (ip, mac string) {
	addr, ok := conn.LocalAddr().(*net.TCPAddr)
	if !ok {
		return "", ""
	}
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		addrs, _ := iface.Addrs()
		for _, candidate := range addrs {
			if subnet, ok := candidate.(*net.IPNet); ok && subnet.IP.Equal(addr.IP) {
				return addr.IP.String(), strings.ReplaceAll(iface.HardwareAddr.String(), ":", "-")
			}
		}
	}
	return addr.IP.String(), ""
}

func (c *Client) keepAlive() {
	stop := context.AfterFunc(c.ctx, func() { _ = bmc.CloseChannel(c.net) })
	defer func() {
		stop()
		c.cancel()
		_ = bmc.CloseChannel(c.net)
	}()
	ticker := time.NewTicker(keepAliveAt)
	defer ticker.Stop()
	powerPoll := time.NewTimer(0)
	defer powerPoll.Stop()
	var followUntil time.Time
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			if c.send(opKeepAlive, nil) != nil {
				return
			}
		case <-c.powerRefresh:
			followUntil = time.Now().Add(powerFollowFor)
			powerPoll.Reset(0)
		case <-powerPoll.C:
			if c.send(opPowerStatus, nil) != nil {
				return
			}
			interval := powerPollInterval
			if time.Now().Before(followUntil) {
				interval = powerFollowInterval
			}
			powerPoll.Reset(interval)
		}
	}
}

// ReadFrame returns the next complete ASPEED frame, including its AMI header.
func (c *Client) ReadFrame() ([]byte, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	frame, err := readFrame(c.reader, c.handlePowerPacket)
	if ctxErr := c.ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		c.cancel()
	}
	return frame, err
}

func (c *Client) send(op uint16, body []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.write(op, 0, body)
}

// write sends one packet with writeMu held.
func (c *Client) write(op, status uint16, body []byte) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	frame := make([]byte, 8, 8+len(body))
	binary.LittleEndian.PutUint16(frame, op)
	binary.LittleEndian.PutUint32(frame[2:], uint32(len(body)))
	binary.LittleEndian.PutUint16(frame[6:], status)
	frame = append(frame, body...)
	if err := c.net.SetWriteDeadline(time.Now().Add(ioTimeout)); err != nil {
		return err
	}
	n, err := c.net.Write(frame)
	if n != len(frame) {
		// Once a write starts, an incomplete packet can desynchronize IVTP.
		// TLS can expose zero payload bytes written after a partial record.
		c.cancel()
		_ = bmc.CloseChannel(c.net)
		if err == nil {
			err = io.ErrShortWrite
		}
	}
	return err
}

func (c *Client) RequestFrameRefresh() error { return c.send(opRefresh, nil) }

// MediaToken is the session token used by IUSB. It is valid until Close.
func (c *Client) MediaToken() string { return c.web.token }

// MediaPlaintextAdvertised reports the BMC's transport hint, not permission to use it.
func (c *Client) MediaPlaintextAdvertised() bool { return c.web.plainMediaAdvertised }

// MediaPorts returns the advertised ports suitable for the selected transport.
func (c *Client) MediaPorts() iusb.Ports { return c.web.mediaPorts }

func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.cancel()
		_ = bmc.CloseChannel(c.net)
		c.closeErr = c.web.logout()
	})
	return c.closeErr
}
