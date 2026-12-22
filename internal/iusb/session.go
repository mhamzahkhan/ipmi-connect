// Package iusb implements the dedicated AMI virtual media sockets.
package iusb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/atenvm"
	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/vmedia"
)

const (
	setupTimeout = 15 * time.Second
	writeTimeout = 5 * time.Second
)

// Ports overrides the default ports for the selected transport. Zero uses the default.
type Ports struct {
	CD, Floppy, Removable int
}

type Options struct {
	Host                  string
	TLS                   bmc.TLSPolicy
	Ports                 Ports
	PlainAdvertised       bool
	AllowInsecureChannels bool
	dial                  func(context.Context, string, string) (net.Conn, error)
}

type mapping struct {
	drive  *vmedia.Drive
	id     uint16
	active bool
	cancel context.CancelFunc
	done   chan struct{}
}

type Session struct {
	opts   Options
	token  string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	closing bool
	drives  map[vmedia.Target]*mapping
	nextID  uint16
	event   string
	workers sync.WaitGroup
}

var _ vmedia.Session = (*Session)(nil)

// New binds media to the lifetime of the console's token. It connects a
// dedicated socket on each Map; the Map context only covers the attach.
func New(ctx context.Context, opts Options, token string) *Session {
	ctx, cancel := context.WithCancel(ctx)
	s := &Session{opts: opts, token: token, ctx: ctx, cancel: cancel,
		done: make(chan struct{}), drives: make(map[vmedia.Target]*mapping)}
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		s.closing = true // no more workers may register once Wait begins
		s.mu.Unlock()
		s.workers.Wait()
		close(s.done)
	}()
	return s
}

func (o Options) plaintext() bool {
	return o.PlainAdvertised && o.AllowInsecureChannels
}

func (p Ports) drivePort(target vmedia.Target, plain bool) (int, error) {
	var advertised, tlsPort, plainPort int
	switch target {
	case vmedia.TargetCD:
		advertised, tlsPort, plainPort = p.CD, 5124, 5120
	case vmedia.TargetFloppy:
		advertised, tlsPort, plainPort = p.Floppy, 5126, 5122
	case vmedia.TargetRemovable:
		advertised, tlsPort, plainPort = p.Removable, 5127, 5123
	default:
		return 0, fmt.Errorf("unknown IUSB drive %s", target)
	}
	if advertised != 0 {
		return advertised, nil
	}
	if plain {
		return plainPort, nil
	}
	return tlsPort, nil
}

func (s *Session) reserve(d *vmedia.Drive, cancel context.CancelFunc) (*mapping, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return nil, s.ctx.Err()
	}
	if s.drives[d.Target] != nil {
		return nil, fmt.Errorf("the %s IUSB drive is already in use", d.Target)
	}
	for {
		s.nextID++
		if s.diskLocked(s.nextID) == nil {
			break
		}
	}
	m := &mapping{drive: d, id: s.nextID, cancel: cancel, done: make(chan struct{})}
	s.drives[d.Target] = m
	s.workers.Add(1)
	return m, nil
}

func (s *Session) Map(ctx context.Context, image vmedia.Image, o vmedia.MapOptions) (uint16, error) {
	if len(s.token) == 0 || len(s.token) > authSize-authToken || strings.ContainsRune(s.token, 0) {
		return 0, errors.New("invalid IUSB session token")
	}
	d, err := vmedia.NewDrive(image, o)
	if err != nil {
		return 0, err
	}
	port, err := s.opts.Ports.drivePort(o.Target, s.opts.plaintext())
	if err != nil {
		return 0, err
	}
	life, cancel := context.WithCancel(s.ctx)
	m, err := s.reserve(d, cancel)
	if err != nil {
		cancel()
		return 0, err
	}
	conn, err := s.attach(ctx, life, port, "vmedia-"+o.Target.String())
	if err != nil {
		s.finish(m, "")
		return 0, err
	}
	s.mu.Lock()
	m.active = true
	s.event = ""
	s.mu.Unlock()
	go s.serve(life, conn, m)
	return m.id, nil
}

func (s *Session) attach(ctx, life context.Context, port int, endpoint string) (net.Conn, error) {
	setup, stop := context.WithTimeout(life, setupTimeout)
	defer stop()
	stopMount := context.AfterFunc(ctx, stop)
	defer stopMount()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dialer := bmc.ChannelDialer{TLS: s.opts.TLS, Plain: s.opts.plaintext(), DialContext: s.opts.dial}
	conn, err := dialer.Dial(setup, s.opts.Host, port, endpoint)
	if errors.Is(err, syscall.ECONNREFUSED) && s.opts.PlainAdvertised && !s.opts.AllowInsecureChannels {
		err = fmt.Errorf("%w; the BMC advertises unencrypted virtual media. Enable Media Encryption on the BMC or restart ipmi-connect with --allow-insecure-channels", err)
	}
	if err == nil {
		interrupt := context.AfterFunc(setup, func() { _ = bmc.CloseChannel(conn) })
		err = authenticate(conn, s.token)
		interrupt()
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	} else if setup.Err() != nil {
		err = setup.Err()
	}
	if err != nil {
		if conn != nil {
			_ = bmc.CloseChannel(conn)
		}
		return nil, fmt.Errorf("%s: %w", endpoint, err)
	}
	return conn, nil
}

func (s *Session) serve(ctx context.Context, conn net.Conn, m *mapping) {
	stop := context.AfterFunc(ctx, func() { _ = bmc.CloseChannel(conn) })
	event, err := serveDrive(conn, m.drive)
	stop()
	_ = bmc.CloseChannel(conn)
	switch {
	case ctx.Err() != nil:
		event = ""
	case err != nil:
		event = fmt.Sprintf("AMI %s drive disconnected: %v", m.drive.Target, err)
	}
	s.finish(m, event)
}

func serveDrive(conn net.Conn, drive *vmedia.Drive) (string, error) {
	target := atenvm.NewTarget(drive)
	for {
		req, err := readPacket(conn)
		if err != nil {
			return "", err
		}
		reply, eject, err := command(req.body, target, drive.BlockSize)
		if err != nil {
			return "", err
		}
		if reply != nil {
			if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
				return "", err
			}
			req.body = reply
			if err := req.write(conn); err != nil {
				return "", err
			}
		}
		if eject {
			return fmt.Sprintf("AMI %s drive ejected", drive.Target), nil
		}
	}
}

func (s *Session) finish(m *mapping, event string) {
	m.cancel()
	s.mu.Lock()
	delete(s.drives, m.drive.Target)
	if event != "" {
		s.event = event
	}
	close(m.done)
	s.mu.Unlock()
	s.workers.Done()
}

func (s *Session) diskLocked(id uint16) *mapping {
	for _, m := range s.drives {
		if m.id == id {
			return m
		}
	}
	return nil
}

func (s *Session) Unmap(disk uint16) error {
	s.mu.Lock()
	m := s.diskLocked(disk)
	s.mu.Unlock()
	if m != nil {
		m.cancel()
		<-m.done
	}
	return nil
}

func (s *Session) Drives() []vmedia.DriveStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	var drives []vmedia.DriveStatus
	for _, m := range s.drives {
		if m.active {
			drives = append(drives, m.drive.Status(m.id))
		}
	}
	return drives
}

func (s *Session) USBReset() error { return errors.ErrUnsupported }

func (s *Session) Done() <-chan struct{} { return s.done }

// Per-drive failures are reported through LastEvent without ending other drives.
func (s *Session) Err() error { return nil }

func (s *Session) LastEvent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.event
}

func (s *Session) Close() error {
	s.cancel()
	<-s.done
	return nil
}
