package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/web"
)

type amiPowerReading struct {
	state string
	err   error
}

type amiPowerReader chan amiPowerReading

func (r amiPowerReader) PowerState() (string, error) {
	reading := <-r
	return reading.state, reading.err
}

func TestAMIPowerPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		srv := &web.Server{}
		reader := make(amiPowerReader, 1)
		defer close(reader)
		reader <- amiPowerReading{state: bmc.PowerStateOn}
		done := make(chan struct{})
		go func() {
			pollAMIPower(ctx, srv, reader)
			close(done)
		}()
		check := func(want string) {
			t.Helper()
			synctest.Wait()
			srv.StateMu.RLock()
			defer srv.StateMu.RUnlock()
			if got := srv.State.PowerState; got != want {
				t.Fatalf("web power state = %s, want %s", got, want)
			}
		}
		check(bmc.PowerStateOn)

		reader <- amiPowerReading{state: bmc.PowerStateOn, err: errors.New("no power reading")}
		time.Sleep(time.Second)
		check(bmc.PowerStateUnknown)

		reader <- amiPowerReading{state: bmc.PowerStateOff}
		time.Sleep(time.Second)
		check(bmc.PowerStateOff)

		cancel()
		<-done
		check(bmc.PowerStateUnknown)
	})
}
