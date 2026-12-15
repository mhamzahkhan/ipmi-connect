package main

import (
	"context"
	"errors"
	"log"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/aspeed"
	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/dell"
	"github.com/mhamzahkhan/ipmi-connect/internal/dvc"
	"github.com/mhamzahkhan/ipmi-connect/internal/trust"
	"github.com/mhamzahkhan/ipmi-connect/internal/web"
)

const (
	dellSessionPollInterval = 15 * time.Second
	// dellIdleFrameWait is how long to wait for the first packet of a new frame.
	dellIdleFrameWait = 3 * time.Second
	// dellChunkGap ends a frame: no continuation chunk within this gap means it is complete.
	dellChunkGap = 40 * time.Millisecond
	// dellStaticRefreshAfter forces a full frame before the BMC's 60s idle-video disconnect.
	dellStaticRefreshAfter = 15 * time.Second
	dellReconnectDelay     = 2 * time.Second
	maxReconnectDelay      = time.Minute
)

// nextBackoff doubles the reconnect delay, capped at maxReconnectDelay.
func nextBackoff(d time.Duration) time.Duration {
	return min(2*d, maxReconnectDelay)
}

// runDell logs in, opens both APCP channels, and starts the keepalive and video goroutines.
// It returns the function that ends the BMC session.
func runDell(ctx context.Context, server *web.Server, host, user, password string, tlsPolicy bmc.TLSPolicy, allowPlainKVM bool) (logout func()) {
	client := dell.NewClient(host, user, password, tlsPolicy)
	client.AllowPlainKVM = allowPlainKVM
	server.Console = client

	server.StateMu.Lock()
	server.State.Model = "Dell PowerEdge C6220 II (AST2300)"
	server.State.Firmware = "Avocent 2.62.5"
	server.StateMu.Unlock()

	log.Printf("[Dell] Initiating login sequence with %s...", host)
	if err := client.Login(); err != nil {
		log.Fatalf("[Dell] Login failed: %v", err)
	}

	if err := client.RefreshKVMTokens(); err != nil {
		fatalAfterLogin(client, "[Dell] Could not get KVM session tokens: %v", err)
	}

	kvmAddr := net.JoinHostPort(bmc.HostName(host), strconv.Itoa(client.VPort)) // without any web port
	log.Printf("[Dell] Connecting Control Channel on %s...", kvmAddr)
	if err := client.ConnectControl(); err != nil {
		fatalAfterLogin(client, "[Dell] Control channel connection failed: %v", err)
	}

	log.Printf("[Dell] Connecting Video Channel on %s...", kvmAddr)
	if err := client.ConnectVideo(); err != nil {
		fatalAfterLogin(client, "[Dell] Video channel connection failed: %v", err)
	}

	if err := client.EnableVideo(); err != nil {
		log.Printf("[Dell] Notice: EnableVideo: %v", err)
	}

	go pollDellSession(ctx, server, client)
	go streamDellVideo(ctx, server, client)
	return client.Logout
}

// fatalAfterLogin logs out before exiting: the BMC allows a single GUI session, and leaving it
// open locks out the next login until the BMC times it out.
func fatalAfterLogin(client *dell.Client, format string, args ...any) {
	log.Printf(format, args...)
	client.Logout()
	os.Exit(1)
}

// pollDellSession keeps the WebGUI session alive and refreshes the reported power state.
func pollDellSession(ctx context.Context, server *web.Server, client *dell.Client) {
	setPower(server, client)
	ticker := time.NewTicker(dellSessionPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := client.KeepAlive(); err != nil {
				log.Printf("[Dell] KeepAlive notice: %v", err)
			}
			setPower(server, client)
		}
	}
}

// setPower records the host power state; a failed read is UNKNOWN rather than a stale value.
func setPower(server *web.Server, client *dell.Client) {
	pwr, err := client.GetPowerState()
	if err != nil {
		pwr = bmc.PowerStateUnknown
	}
	server.StateMu.Lock()
	server.State.PowerState = pwr
	server.StateMu.Unlock()
}

// streamDellVideo reassembles ASPEED frames from video packets and forwards them to the browser.
func streamDellVideo(ctx context.Context, srv *web.Server, client *dell.Client) {
	log.Printf("[Dell] Starting live video streaming loop...")

	var frames frameAssembler
	var width, height uint16
	lastPktTime := time.Now()
	seenSelectors := map[[2]byte]bool{}
	decoder := aspeed.NewDecoder()
	dvcDecoder := dvc.NewDecoder() // iDRAC7/8 send DVC instead of ASPEED
	decoded, fpsStart := 0, time.Now()

	// send decodes a whole frame into the picture and hands it to the browsers. Every frame covers
	// the screen from the origin. The decoder keeps state across frames (and reconnects): each
	// frame only updates blocks of the previous picture.
	send := func(f *dell.VideoPacket) {
		if f == nil {
			return
		}
		h := aspeed.Header{
			Width: int(f.Width), Height: int(f.Height), Mode420: f.Mode420,
			LumaSelector: f.LumaSelector, ChromaSelector: f.ChromaSelector,
		}
		if err := decoder.Decode(h, f.Bitstream); err != nil {
			log.Printf("[Dell] Dropping undecodable frame: %v", err)
			return
		}
		decoded++
		srv.UpdateScreen(h.Width, h.Height, decoder.Frame())
	}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		if elapsed := time.Since(fpsStart); elapsed >= time.Second {
			srv.SetFPS(int(float64(decoded)/elapsed.Seconds() + 0.5))
			decoded, fpsStart = 0, time.Now()
		}

		readTimeout := dellIdleFrameWait
		if frames.inProgress() {
			readTimeout = dellChunkGap
		}

		pkt, err := client.ReadVideoPacketWithTimeout(readTimeout)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				// A pause while accumulating chunks means the frame is complete.
				send(frames.take())

				if time.Since(lastPktTime) > dellStaticRefreshAfter {
					_ = client.RequestFrameRefresh()
					lastPktTime = time.Now()
				}
				continue
			}
			if ctx.Err() != nil {
				return // shutting down: the read failed because Logout closed the channels
			}
			log.Printf("[Dell] Video stream interrupted (%v). Attempting automatic reconnection...", err)
			frames.take() // a partial frame would decode as garbage
			dvcDecoder.DropPartialFrame()
			if !reconnectDell(ctx, client) {
				if ctx.Err() == nil {
					srv.SetStatus("KVM stopped: the BMC's channel is not trusted; see the log")
				}
				return
			}
			// Blocks decoded before the drop may be stale or damaged: start from a full frame.
			if err := client.RequestFrameRefresh(); err != nil {
				log.Printf("[Dell] Refresh after reconnect: %v", err)
			}
			lastPktTime = time.Now()
			continue
		}

		if pkt == nil {
			continue
		}
		lastPktTime = time.Now()

		if pkt.DVC != 0 {
			sendDVC(srv, dvcDecoder, pkt, &decoded)
			continue
		}
		if pkt.Flags&1 != 0 {
			if pkt.Width != width || pkt.Height != height {
				width, height = pkt.Width, pkt.Height
				log.Printf("[Dell] Host video mode is %dx%d", width, height)
			}
			if sel := [2]byte{pkt.LumaSelector, pkt.ChromaSelector}; !seenSelectors[sel] {
				seenSelectors[sel] = true
				log.Printf("[Dell] Video quantisation tables: luma %d, chroma %d", sel[0], sel[1])
			}
		}
		send(frames.add(pkt))
	}
}

// sendDVC feeds one DVC packet to the decoder, which buffers a frame across packets, and hands
// each finished frame to the browsers.
func sendDVC(srv *web.Server, decoder *dvc.Decoder, pkt *dell.VideoPacket, decoded *int) {
	w, h := int(pkt.Width), int(pkt.Height)
	oldW, oldH := decoder.Size()
	done, err := decoder.Add(pkt.DVC, w, h, pkt.Flags, pkt.Bitstream)
	if err != nil {
		log.Printf("[Dell] Dropping undecodable DVC frame: %v", err)
		return
	}
	if w != oldW || h != oldH {
		log.Printf("[Dell] Host video mode is %dx%d (DVC)", w, h)
	}
	if done {
		*decoded++
		srv.UpdateScreen(w, h, decoder.Frame())
	}
}

// reconnectDell retries with exponential backoff until the channels are back (true), ctx is
// cancelled, or the failure is one retrying cannot fix: an untrusted certificate or a KVM port
// without TLS, which need the user's decision (false).
func reconnectDell(ctx context.Context, client *dell.Client) bool {
	delay := dellReconnectDelay
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
		}
		if err := client.Reconnect(); err != nil {
			if trust.IsTrustError(err) || errors.Is(err, dell.ErrPlainAPCP) {
				log.Printf("[Dell] KVM stopped: %v", err)
				return false
			}
			delay = nextBackoff(delay)
			log.Printf("[Dell] Reconnection attempt failed: %v; retrying in %v", err, delay)
			continue
		}
		log.Printf("[Dell] Reconnected successfully to video channel. Resuming video stream.")
		return true
	}
}
