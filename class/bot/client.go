package bot

import "github.com/ardnew/softusb/usb"

// Link performs complete synchronous bulk transfers, returning only after native
// retirement and handback. Result preserves partial bytes/status/cause; Code is
// admission/owner failure.
//
// Reset is the class reset, not a physical bus reset. ClearHalt performs the
// native pipe clear including toggle restart.
type Link interface {
	Transfer(Direction, []byte) (usb.Result, usb.Code)
	Reset() usb.Code
	ClearHalt(Direction) usb.Code
}

type CommandResult struct {
	CSW
	Transferred uint32
	Relevant    uint32
	DataStatus  usb.Code
	DataCause   int64
}

// Client is a sequential BOT host, independent of Device and command decoding.
// [Failed] command status is a valid transport result; inspect CSW.Status. A
// [PhaseError] result includes completed Reset [Recovery], or a non-OK Code if
// that recovery failed.
//
// No SCSI command, hidden media write, or automatic retry is invented here.
// Caller payloads are borrowed only for Execute.
type Client struct {
	link          Link
	maxLUN        uint8
	tag           uint32
	cbw           [CBWSize]byte
	csw           [CSWSize]byte
	needsRecovery bool
}

func (c *Client) Init(link Link, maxLUN uint8) usb.Code {
	if c.needsRecovery {
		return usb.Busy
	}
	if link == nil || maxLUN > 15 {
		return usb.Malformed
	}
	c.link, c.maxLUN = link, maxLUN
	return usb.OK
}

// Recover uses exactly the mandated class Reset, Clear-IN, Clear-OUT order.
// A failed step leaves recovery incomplete; there is no retry or reset loop.
func (c *Client) Recover() usb.Code {
	if c.link == nil {
		return usb.InvalidState
	}
	c.needsRecovery = true
	if code := c.link.Reset(); code != usb.OK {
		return code
	}
	if code := c.link.ClearHalt(DataIn); code != usb.OK {
		return code
	}
	if code := c.link.ClearHalt(DataOut); code != usb.OK {
		return code
	}
	c.needsRecovery = false
	return usb.OK
}

func (c *Client) Execute(
	lun uint8,
	direction Direction,
	cdb, payload []byte,
) (CommandResult, usb.Code) {
	if c.link == nil || c.needsRecovery {
		return CommandResult{}, usb.InvalidState
	}
	if lun > c.maxLUN || len(cdb) < 1 || len(cdb) > 16 ||
		uint64(len(payload)) > uint64(^uint32(0)) ||
		direction > DataOut ||
		(len(payload) != 0 && direction == DataNone) {
		return CommandResult{}, usb.Malformed
	}
	c.tag++ // Opaque tag, not a resource generation; all bit patterns are valid.
	command := CBW{
		Tag: c.tag, Length: uint32(len(payload)), Direction: direction,
		LUN: lun, CDBLength: uint8(len(cdb)),
	}
	copy(command.CDB[:], cdb)
	if code := command.MarshalTo(c.cbw[:]); code != usb.OK {
		return CommandResult{}, code
	}
	result := CommandResult{}
	native, code := c.transfer(DataOut, c.cbw[:])
	if code != usb.OK || native.Bytes != CBWSize {
		if code == usb.OK {
			code = usb.IOFailure
		}
		return result, c.failure(code)
	}
	if len(payload) != 0 {
		native, code = c.transfer(direction, payload)
		result.Transferred = uint32(native.Bytes)
		result.DataStatus, result.DataCause = native.Status, native.Cause
		if code == usb.Stall {
			if code = c.link.ClearHalt(direction); code != usb.OK {
				c.needsRecovery = true
				return result, code
			}
		} else if code != usb.OK {
			return result, c.failure(code)
		}
	}
	native, code = c.transfer(DataIn, c.csw[:])
	if code == usb.Stall {
		if code = c.link.ClearHalt(DataIn); code != usb.OK {
			c.needsRecovery = true
			return result, code
		}
		native, code = c.transfer(DataIn, c.csw[:])
	}
	if code != usb.OK {
		return result, c.failure(code)
	}
	status, code := DecodeCSW(c.csw[:native.Bytes])
	if code != usb.OK {
		return result, c.failure(code)
	}
	if code = status.Validate(command); code != usb.OK {
		return result, c.failure(code)
	}
	result.CSW = status
	if status.Status == PhaseError {
		return result, c.Recover()
	}
	result.Relevant = command.Length - status.Residue
	if result.Relevant > result.Transferred {
		return result, c.failure(usb.Malformed)
	}
	return result, usb.OK
}

func (c *Client) transfer(
	direction Direction,
	buffer []byte,
) (usb.Result, usb.Code) {
	result, code := c.link.Transfer(direction, buffer)
	if result.Bytes < 0 || result.Bytes > len(buffer) ||
		result.Status > usb.MissedService ||
		len(result.Packets) != 0 {
		return usb.Result{}, usb.AdapterFault
	}
	if code != usb.OK {
		return result, code
	}
	return result, result.Status
}

func (c *Client) failure(reason usb.Code) usb.Code {
	if code := c.Recover(); code != usb.OK {
		return code
	}
	return reason
}
