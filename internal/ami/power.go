package ami

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

const (
	powerPollInterval   = 15 * time.Second
	powerStateMaxAge    = 2 * powerPollInterval
	powerFollowInterval = time.Second
	powerFollowFor      = 30 * time.Second
)

// PowerControl sends one IVTP command and waits for the BMC's result.
// An acknowledged command does not establish that the host changed state.
func (c *Client) PowerControl(action bmc.PowerAction) error {
	var status uint16
	switch action {
	case bmc.PowerOff:
		status = 0
	case bmc.PowerOn:
		status = 1
	case bmc.PowerCycle:
		status = 2
	case bmc.PowerReset:
		status = 3
	case bmc.PowerSoftOff:
		status = 5
	default:
		return fmt.Errorf("unknown chassis power action %q", action)
	}

	reply := make(chan byte, 1)
	c.powerMu.Lock()
	if err := c.ctx.Err(); err != nil {
		c.powerMu.Unlock()
		return err
	}
	// Opcode 36 has no command identifier. A late reply must not be used
	// to complete a different action.
	if c.powerReply != nil {
		c.powerMu.Unlock()
		return errors.New("AMI is still awaiting the previous power reply; wait for it or reconnect before sending another command")
	}
	c.powerReply = reply
	c.powerMu.Unlock()

	c.writeMu.Lock()
	err := c.write(opPowerControl, status, nil)
	c.writeMu.Unlock()
	if err != nil {
		return fmt.Errorf("AMI power %s dispatch: %w", action, err)
	}
	select {
	case c.powerRefresh <- struct{}{}:
	default:
	}

	wait, cancel := context.WithTimeout(c.ctx, ioTimeout)
	defer cancel()
	select {
	case result := <-reply:
		if result != 0 {
			return fmt.Errorf("AMI BMC reported failure for power action %s (status %d)", action, result)
		}
		return nil
	case <-wait.Done():
		if wait.Err() == context.DeadlineExceeded {
			return fmt.Errorf("AMI power %s sent; result unknown (%w). Check the host state and reconnect if the BMC does not reply", action, wait.Err())
		}
		return fmt.Errorf("AMI power %s sent; BMC result unknown: %w", action, wait.Err())
	}
}

// PowerState returns the latest IVTP status without performing I/O.
func (c *Client) PowerState() (string, error) {
	c.powerMu.Lock()
	defer c.powerMu.Unlock()
	if err := c.ctx.Err(); err != nil {
		return bmc.PowerStateUnknown, err
	}
	if c.powerSeen.IsZero() || time.Since(c.powerSeen) >= powerStateMaxAge {
		return bmc.PowerStateUnknown, nil
	}
	switch c.powerStatus {
	case 0:
		return bmc.PowerStateOff, nil
	case 1:
		return bmc.PowerStateOn, nil
	default:
		return bmc.PowerStateUnknown, nil
	}
}

func (c *Client) handlePowerPacket(op uint16, status byte) {
	c.powerMu.Lock()
	defer c.powerMu.Unlock()
	switch op {
	case opPowerStatus:
		c.powerStatus, c.powerSeen = status, time.Now()
	case opPowerReply:
		if c.powerReply != nil {
			c.powerReply <- status
			c.powerReply = nil
		}
	}
}
