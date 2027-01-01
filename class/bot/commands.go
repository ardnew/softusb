// Package bot implements USB Mass Storage Bulk-Only Transport. It does not
// assume that a command transport owns physical media or endpoint HALT state.
package bot

import "github.com/ardnew/softusb/usb"

type Direction uint8

const (
	DataNone Direction = iota
	DataIn
	DataOut
)

// Plan is the command's intended direction and relevant data length, independent
// of the host's [CBW] expectation.
//
// Prepare must not read, write, or flush media.
type Plan struct {
	Direction Direction
	Bytes     uint64
}

type Status uint8

const (
	Passed Status = iota
	Failed
	PhaseError
)

// Commands has one sequential owner. Prepare decodes a CDB and reserves command
// state.
//
// An unsupported command returns a no-data plan and a pending [Failed]
// status/sense, not a USB stall or transport failure.
//
// Read/Write preserve partial progress. Finish commits supported no-data actions
// and returns command status. Abort ends transport ownership without clearing
// media state, sense, or HALT.
//
// Buffers and CDBs are borrowed only during calls, never retained.
type Commands interface {
	Prepare(lun uint8, cdb []byte) (Plan, usb.Code)
	Read([]byte) (int, usb.Code)
	Write([]byte) (int, usb.Code)
	Finish() (Status, usb.Code)
	Abort() usb.Code
}
