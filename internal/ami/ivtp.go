package ami

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	opHID                = 1
	opRefresh            = 5
	opResume             = 6
	opStop               = 8
	opValidate           = 18
	opValidated          = 19
	opAccepted           = 23
	opFragment           = 25
	opPowerStatus        = 34
	opPowerControl       = 35
	opPowerReply         = 36
	opKeepAlive          = 57
	opConnectionComplete = 58

	maxFrameBytes = 8 << 20
	maxControl    = 64 << 10
)

func readHeader(r io.Reader) (op, status uint16, size int, err error) {
	var h [8]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, 0, 0, err
	}
	op = binary.LittleEndian.Uint16(h[:])
	n := binary.LittleEndian.Uint32(h[2:])
	limit := uint32(maxControl)
	if op == opFragment {
		limit = maxFrameBytes + 2
	}
	if n > limit {
		return 0, 0, 0, fmt.Errorf("IVTP opcode %d exceeds payload limit: %d bytes", op, n)
	}
	return op, binary.LittleEndian.Uint16(h[6:]), int(n), nil
}

func discard(r io.Reader, n int) error {
	_, err := io.CopyN(io.Discard, r, int64(n))
	return err
}

func readFrame(r io.Reader, recordPowerStatus func(status uint16, size int)) ([]byte, error) {
	var frame []byte
	var next int
	active := false
	for {
		op, status, size, err := readHeader(r)
		if err != nil {
			return nil, err
		}
		switch op {
		case opStop:
			return nil, fmt.Errorf("BMC stopped the IVTP session (status %d)", status)
		case opFragment:
			if size < 2 {
				return nil, errors.New("truncated IVTP fragment number")
			}
			var number [2]byte
			if _, err := io.ReadFull(r, number[:]); err != nil {
				return nil, err
			}
			field := binary.LittleEndian.Uint16(number[:])
			index, last := int(field&0x7fff), field&0x8000 != 0
			if index == 0 {
				active, next, frame = true, 0, frame[:0]
			}
			size -= 2
			if !active || index != next {
				active = false
				if err := discard(r, size); err != nil {
					return nil, err
				}
				continue
			}
			if size > maxFrameBytes-len(frame) {
				return nil, errors.New("IVTP frame exceeds size limit")
			}
			start := len(frame)
			frame = append(frame, make([]byte, size)...)
			if _, err := io.ReadFull(r, frame[start:]); err != nil {
				return nil, err
			}
			if last {
				if len(frame) == 0 {
					return nil, errors.New("empty IVTP frame")
				}
				return frame, nil
			}
			next++
		case opPowerStatus, opPowerReply:
			if err := discard(r, size); err != nil {
				return nil, err
			}
			// A control reply is not a state report, and its result codes are unverified.
			if op == opPowerStatus {
				recordPowerStatus(status, size)
			}
		default:
			if err := discard(r, size); err != nil {
				return nil, err
			}
		}
	}
}
