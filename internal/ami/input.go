package ami

import (
	"encoding/binary"
	"slices"
)

// SetFrameSize updates the coordinates used by the absolute USB mouse.
func (c *Client) SetFrameSize(w, h int) {
	if w <= 0 || h <= 0 {
		return
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.width, c.height = w, h
}

func (c *Client) SendKeyEvent(down bool, usage uint16) error {
	if usage < 4 || usage > 255 {
		return nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if usage >= 0xe0 && usage <= 0xe7 {
		bit := byte(1 << (usage - 0xe0))
		if down {
			c.modifiers |= bit
		} else {
			c.modifiers &^= bit
		}
	} else if slot := slices.Index(c.keys[:], byte(usage)); slot >= 0 {
		if !down {
			copy(c.keys[slot:], c.keys[slot+1:])
			c.keys[len(c.keys)-1] = 0
		}
	} else if slot := slices.Index(c.keys[:], 0); down && slot >= 0 {
		c.keys[slot] = byte(usage)
	}
	report := [8]byte{c.modifiers}
	copy(report[2:], c.keys[:])
	return c.hid(48, 16, 0, report[:])
}

func (c *Client) SendPointerEvent(buttons byte, x, y uint16) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	// RFB numbers middle before right; HID numbers them the other way round.
	report := [6]byte{buttons&1 | (buttons&2)<<1 | (buttons&4)>>1}
	binary.LittleEndian.PutUint16(report[1:], scaleCoordinate(x, c.width))
	binary.LittleEndian.PutUint16(report[3:], scaleCoordinate(y, c.height))
	switch {
	case buttons&8 != 0:
		report[5] = 1
	case buttons&16 != 0:
		report[5] = 0xff
	}
	return c.hid(49, 32, 1, report[:])
}

func scaleCoordinate(v uint16, extent int) uint16 {
	return uint16((min(int(v), extent)*32767 + extent/2) / extent)
}

// hid wraps a report in IUSB and sends it with writeMu held.
func (c *Client) hid(device, protocol, iface byte, report []byte) error {
	var body [41]byte // 32-byte IUSB header, report length, up to 8 bytes of HID data
	copy(body[:], "IUSB    ")
	body[8], body[10] = 1, 32
	binary.LittleEndian.PutUint32(body[12:], uint32(1+len(report)))
	body[17], body[18], body[19], body[20], body[21] = device, protocol, 0x80, 2, iface
	binary.LittleEndian.PutUint32(body[24:], c.sequence)
	c.sequence++
	var sum byte
	for _, b := range body[:32] {
		sum += b
	}
	body[11] = -sum
	body[32] = byte(len(report))
	copy(body[33:], report)
	return c.write(opHID, 0, body[:33+len(report)])
}
