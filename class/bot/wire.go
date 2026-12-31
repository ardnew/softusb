package bot

import (
	"encoding/binary"

	"github.com/ardnew/softusb/usb"
)

const (
	CBWSize = 31
	CSWSize = 13
)

// CBW owns its CDB bytes. Length zero ignores the direction bit on the wire.
type CBW struct {
	Tag, Length uint32
	Direction   Direction
	LUN         uint8
	CDBLength   uint8
	CDB         [16]byte
}

func DecodeCBW(src []byte) (CBW, usb.Code) {
	if len(src) != CBWSize ||
		binary.LittleEndian.Uint32(src[:4]) != 0x43425355 {
		return CBW{}, usb.Malformed
	}
	if src[12]&0x7f != 0 || src[13]&0xf0 != 0 || src[14] == 0 || src[14] > 16 {
		return CBW{}, usb.Malformed
	}
	v := CBW{
		Tag: binary.LittleEndian.Uint32(src[4:8]),
		Length: binary.LittleEndian.Uint32(
			src[8:12],
		),
		LUN:       src[13],
		CDBLength: src[14],
	}
	if v.Length != 0 {
		v.Direction = DataOut
		if src[12]&0x80 != 0 {
			v.Direction = DataIn
		}
	}
	copy(v.CDB[:], src[15:31])
	return v, usb.OK
}

func (v CBW) MarshalTo(dst []byte) usb.Code {
	if len(dst) < CBWSize {
		return usb.ShortBuffer
	}
	if v.LUN > 15 || v.CDBLength == 0 || v.CDBLength > 16 ||
		(v.Length != 0 && v.Direction != DataIn && v.Direction != DataOut) {
		return usb.Malformed
	}
	binary.LittleEndian.PutUint32(dst[:4], 0x43425355)
	binary.LittleEndian.PutUint32(dst[4:8], v.Tag)
	binary.LittleEndian.PutUint32(dst[8:12], v.Length)
	dst[12] = 0
	if v.Length != 0 && v.Direction == DataIn {
		dst[12] = 0x80
	}
	dst[13], dst[14] = v.LUN, v.CDBLength
	copy(dst[15:31], v.CDB[:])
	return usb.OK
}

type CSW struct {
	Tag, Residue uint32
	Status       Status
}

func DecodeCSW(src []byte) (CSW, usb.Code) {
	if len(src) != CSWSize ||
		binary.LittleEndian.Uint32(src[:4]) != 0x53425355 ||
		Status(src[12]) > PhaseError {
		return CSW{}, usb.Malformed
	}
	return CSW{
		Tag:     binary.LittleEndian.Uint32(src[4:8]),
		Residue: binary.LittleEndian.Uint32(src[8:12]), Status: Status(src[12]),
	}, usb.OK
}

func (v CSW) MarshalTo(dst []byte) usb.Code {
	if len(dst) < CSWSize {
		return usb.ShortBuffer
	}
	if v.Status > PhaseError {
		return usb.Malformed
	}
	binary.LittleEndian.PutUint32(dst[:4], 0x53425355)
	binary.LittleEndian.PutUint32(dst[4:8], v.Tag)
	binary.LittleEndian.PutUint32(dst[8:12], v.Residue)
	dst[12] = byte(v.Status)
	return usb.OK
}

// Validate compares one [CSW] with its command. Phase Error explicitly ignores
// residue (BOT 6.3.2); otherwise relevant bytes cannot exceed expectation.
func (v CSW) Validate(command CBW) usb.Code {
	if v.Tag != command.Tag || v.Status > PhaseError ||
		(v.Status != PhaseError && v.Residue > command.Length) {
		return usb.Malformed
	}
	return usb.OK
}
