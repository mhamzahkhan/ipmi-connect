package ami

import (
	"fmt"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

var _ bmc.PowerReader = (*Client)(nil)

// PowerControl dispatches one IVTP command. A successful write does not
// establish that the BMC accepted or executed it.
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

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if err := c.write(opPowerControl, status, nil); err != nil {
		return fmt.Errorf("AMI power %s dispatch: %w", action, err)
	}
	return nil
}

func (c *Client) recordPowerStatus(status uint16, size int) {
	// Interpret only the candidate header-only 0/1 state format. See
	// docs/ami-megarac.md for the limits of the available wire evidence.
	if size == 0 && status <= 1 {
		c.power.Store(uint32(status) + 1)
		return
	}
	c.power.Store(0)
}

// PowerState returns the latest unsolicited IVTP state report for this session.
func (c *Client) PowerState() (string, error) {
	state := c.power.Load()
	if c.ctx.Err() != nil {
		return bmc.PowerStateUnknown, nil
	}
	switch state {
	case 1:
		return bmc.PowerStateOff, nil
	case 2:
		return bmc.PowerStateOn, nil
	default:
		return bmc.PowerStateUnknown, nil
	}
}
