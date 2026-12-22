package iusb

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	signature   = "IUSB    "
	headerLen   = 32
	envelopeLen = 29
	maxTransfer = 128 << 10
	maxPayload  = maxTransfer + 4096

	cdbOffset      = 9
	statusOffset   = 21
	responseLength = 25
	authStatus     = 30
	authToken      = 31
	authSize       = 128

	opACK  = 0xf1
	opAuth = 0xf2
	opKill = 0xf6
)

type packet struct {
	instance byte
	sequence uint32
	body     []byte
}

func readPacket(r io.Reader) (packet, error) {
	var hdr [headerLen]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return packet{}, err
	}
	// MegaRAC can leave the length field unset even though all 32 bytes
	// are present, including on the redirection acknowledgement.
	if string(hdr[:8]) != signature || (hdr[10] != 0 && hdr[10] != headerLen) {
		return packet{}, errors.New("invalid IUSB packet header")
	}
	n := binary.LittleEndian.Uint32(hdr[12:])
	if n > maxPayload {
		return packet{}, fmt.Errorf("IUSB payload exceeds size limit (%d bytes)", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return packet{}, err
	}
	return packet{instance: hdr[23], sequence: binary.LittleEndian.Uint32(hdr[24:]), body: body}, nil
}

func (p packet) write(w io.Writer) error {
	out := make([]byte, headerLen, headerLen+len(p.body))
	copy(out, signature)
	out[8], out[10] = 1, headerLen
	binary.LittleEndian.PutUint32(out[12:], uint32(len(p.body)))
	// All three devices use type 5 in this protocol; the port selects the drive.
	out[17], out[18], out[19], out[23] = 5, 1, 0x80, p.instance
	binary.LittleEndian.PutUint32(out[24:], p.sequence)
	var sum byte
	for _, b := range out {
		sum += b
	}
	out[11] = -sum
	out = append(out, p.body...)
	n, err := w.Write(out)
	if err == nil && n != len(out) {
		return io.ErrShortWrite
	}
	return err
}

func authenticate(conn io.ReadWriter, token string) error {
	var auth [authSize]byte
	auth[cdbOffset] = opAuth
	copy(auth[authToken:], token)
	if err := (packet{body: auth[:]}).write(conn); err != nil {
		return fmt.Errorf("send IUSB authentication: %w", err)
	}
	reply, err := readPacket(conn)
	if err != nil {
		return fmt.Errorf("read IUSB acknowledgement: %w", err)
	}
	if len(reply.body) <= authStatus || reply.body[cdbOffset] != opACK {
		return errors.New("invalid IUSB authentication reply")
	}
	if status := reply.body[authStatus]; status != 1 {
		return fmt.Errorf("BMC rejected IUSB redirection (status %d)", status)
	}
	return nil
}
