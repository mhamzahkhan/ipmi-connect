package iusb

import (
	"encoding/binary"
	"errors"

	"github.com/mhamzahkhan/ipmi-connect/internal/atenvm"
)

// command translates between the IUSB envelope and the shared SCSI/MMC
// emulation. IUSB carries status and sense immediately after the 12-byte CDB.
func command(req []byte, target atenvm.SCSITarget, blockSize uint32) (reply []byte, eject bool, err error) {
	if len(req) > cdbOffset && req[cdbOffset] == opKill {
		return nil, true, nil
	}
	if len(req) < envelopeLen {
		return nil, false, errors.New("truncated IUSB command envelope")
	}
	cdb := req[cdbOffset:statusOffset]
	transfer := binary.LittleEndian.Uint32(req)
	op := cdb[0]
	if transfer > maxTransfer {
		return nil, false, errors.New("IUSB transfer exceeds size limit")
	}
	envelope := req
	var data []byte
	ok := true
	switch op {
	case atenvm.CmdRead10, atenvm.CmdRead12, atenvm.CmdWrite10, atenvm.CmdWrite12:
		blocks := uint32(binary.BigEndian.Uint16(cdb[7:]))
		if op == atenvm.CmdRead12 || op == atenvm.CmdWrite12 {
			blocks = binary.BigEndian.Uint32(cdb[6:])
		}
		n := uint64(blocks) * uint64(blockSize)
		if n > maxTransfer {
			return nil, false, errors.New("IUSB block count exceeds transfer limit")
		}
		if op == atenvm.CmdWrite10 || op == atenvm.CmdWrite12 {
			// A WRITE puts its data in the tail of the request. Its reply
			// echoes the whole request, with zero data-in after that echo.
			if int(n) > len(req)-envelopeLen {
				return nil, false, errors.New("truncated IUSB write data")
			}
			ok = target.WriteData(cdb, req[len(req)-int(n):]) == atenvm.CSWStatusGood
		} else {
			// The CDB is authoritative for block transfers in the working protocol.
			data, ok = target.Execute(cdb, uint32(n))
		}
	case atenvm.CmdStartStopUnit:
		eject = cdb[4]&3 == 2 // LoEj set and Start clear
	case 0x15, 0x55: // MODE SELECT(6/10): no drive settings to change
		// Parameter data, when present, is not part of the reply envelope.
		if int(transfer) <= len(req)-envelopeLen {
			envelope = req[:len(req)-int(transfer)]
		}
	default:
		if op < 0xf0 { // reserved AMI controls only need an envelope acknowledgement
			// Some firmware fills the transfer field only for block commands.
			if transfer == 0 {
				transfer = maxTransfer
			}
			data, ok = target.Execute(cdb, transfer)
		}
	}
	var status [4]byte
	if !ok {
		data = nil
		status[0] = 1
		status[1], status[2], status[3] = target.PeekSense()
	}
	if len(envelope)+len(data) > maxPayload {
		return nil, false, errors.New("IUSB response exceeds size limit")
	}
	reply = make([]byte, len(envelope), len(envelope)+len(data))
	copy(reply, envelope)
	copy(reply[statusOffset:responseLength], status[:])
	binary.LittleEndian.PutUint32(reply, uint32(len(data)))
	binary.LittleEndian.PutUint32(reply[responseLength:], uint32(len(data)))
	return append(reply, data...), eject, nil
}
