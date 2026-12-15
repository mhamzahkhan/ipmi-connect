package main

import (
	"context"
	"log"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/ami"
	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/iusb"
	"github.com/mhamzahkhan/ipmi-connect/internal/vmedia"
	"github.com/mhamzahkhan/ipmi-connect/internal/web"
)

type amiConsole struct {
	// AMI polls its session cache continuously, so it does not need the
	// web server's additional PowerReader polling after dispatch.
	bmc.Console
	*vmedia.Manager
}

func runAMI(ctx context.Context, srv *web.Server, opts options, user, password string, tlsPolicy bmc.TLSPolicy) (func(), error) {
	life, cancel := context.WithCancel(ctx)
	client, err := ami.Dial(life, ami.Options{
		Host: opts.Host, User: user, Password: password, TLS: tlsPolicy, AllowInsecureChannels: opts.AllowInsecureChannels,
	})
	if err != nil {
		cancel()
		return nil, err
	}
	media := vmedia.NewManager(func(ctx context.Context) (vmedia.Session, error) {
		if err := life.Err(); err != nil {
			return nil, err
		}
		return iusb.New(life, iusb.Options{Host: opts.Host, TLS: tlsPolicy, Plain: client.MediaPlaintext()}, client.MediaToken()), nil
	})
	srv.Console = &amiConsole{client, media}
	srv.StateMu.Lock()
	if srv.State.Model == "" {
		srv.State.Model = "AMI MegaRAC"
	}
	srv.State.Authenticated = true
	srv.State.USBResetUnsupported = true
	srv.StateMu.Unlock()

	powerDone := make(chan struct{})
	go func() {
		defer close(powerDone)
		pollAMIPower(life, srv, client)
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		streamAMI(life, srv, client)
		cancel()
		<-powerDone
		media.Close()
		if err := client.Close(); err != nil {
			log.Printf("[AMI] %v", err)
		}
	}()
	return func() {
		cancel()
		<-done
	}, nil
}

func pollAMIPower(ctx context.Context, srv *web.Server, client bmc.PowerReader) {
	set := func(state string) {
		srv.StateMu.Lock()
		srv.State.PowerState = state
		srv.StateMu.Unlock()
	}
	defer set(bmc.PowerStateUnknown)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		state, err := client.PowerState()
		if err != nil {
			state = bmc.PowerStateUnknown
		}
		set(state)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func streamAMI(ctx context.Context, srv *web.Server, client *ami.Client) {
	var decoder ami.VideoDecoder
	var lastDecodeLog time.Time
	n, since := 0, time.Now()
	for {
		frame, err := client.ReadFrame()
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("[AMI] KVM stream ended: %v", err)
				srv.StateMu.Lock()
				srv.State.Connected, srv.State.Authenticated, srv.State.FPS = false, false, 0
				srv.State.StatusText = "AMI KVM disconnected; restart ipmi-connect to reconnect"
				srv.StateMu.Unlock()
			}
			return
		}
		elapsed := time.Since(since)
		if elapsed >= time.Second {
			srv.SetFPS(int(float64(n)/elapsed.Seconds() + 0.5))
			n, since = 0, time.Now()
		}
		w, h, rgba, err := decoder.Decode(frame)
		if err != nil {
			if time.Since(lastDecodeLog) >= 5*time.Second {
				log.Printf("[AMI] Dropping undecodable frame: %v", err)
				lastDecodeLog = time.Now()
			}
			continue
		}
		n++
		client.SetFrameSize(w, h)
		srv.UpdateScreen(w, h, rgba)
	}
}
