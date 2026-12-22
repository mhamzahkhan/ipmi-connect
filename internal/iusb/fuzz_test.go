package iusb

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/mhamzahkhan/ipmi-connect/internal/atenvm"
	"github.com/mhamzahkhan/ipmi-connect/internal/vmedia"
)

func FuzzPacket(f *testing.F) {
	f.Add(zeroLengthACK())
	f.Add(mediaPacket(scsiRequest(0x28, 1, 1, 512)))
	oversized := mediaPacket(nil)
	binary.LittleEndian.PutUint32(oversized[12:], ^uint32(0))
	f.Add(oversized)
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := readPacket(bytes.NewReader(data))
		if err == nil && (len(p.body) > maxPayload || len(p.body) > len(data)-headerLen) {
			t.Fatalf("invalid packet body length %d", len(p.body))
		}
	})
}

func FuzzCommand(f *testing.F) {
	f.Add(scsiRequest(0x28, 0, 1, 512), false)
	f.Add(append(scsiRequest(0x2a, 0, 1, 2048), make([]byte, 2048)...), true)
	f.Add(scsiRequest(0x28, 8, 1, 512), false)
	f.Add(scsiRequest(0xa8, 0, 65535, 0), false)
	f.Fuzz(func(t *testing.T, data []byte, cd bool) {
		kind := vmedia.TargetRemovable
		if cd {
			kind = vmedia.TargetCD
		}
		image := &memoryImage{}
		d, err := vmedia.NewDrive(image, vmedia.MapOptions{Target: kind, Size: int64(len(image))})
		if err != nil {
			t.Fatal(err)
		}
		reply, _, err := command(data, atenvm.NewTarget(d), d.BlockSize)
		if err == nil && reply != nil && (len(reply) < envelopeLen || len(reply) > maxPayload) {
			t.Fatalf("invalid response length %d", len(reply))
		}
		if reply != nil && reply[21] != 0 && (reply[21] != 1 || reply[22] == 0 || binary.LittleEndian.Uint32(reply[25:]) != 0) {
			t.Fatalf("invalid failure status or data length: %x", reply[21:29])
		}
		if cd && *image != (memoryImage{}) {
			t.Fatal("a command changed read-only media")
		}
	})
}

type memoryImage [4096]byte

func (m *memoryImage) ReadAt(buf []byte, off int64) (int, error) {
	return copy(buf, m[off:]), nil
}

func (m *memoryImage) WriteAt(buf []byte, off int64) (int, error) {
	return copy(m[off:], buf), nil
}
