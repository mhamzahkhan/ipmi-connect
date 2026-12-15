package ami

import (
	"errors"
	"fmt"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
)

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
		return errors.New("graceful shutdown is not supported on AMI MegaRAC IVTP")
	default:
		return fmt.Errorf("unknown chassis power action %q", action)
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.write(opPowerControl, status, nil); err != nil {
		return fmt.Errorf("AMI power %s dispatch: %w", action, err)
	}
	return nil
}
