package scsi

import (
	"errors"
	"io"
	"math"
	"unicode/utf8"

	"github.com/ardnew/softusb/class/bot"
	"github.com/ardnew/softusb/usb"
)

const (
	maxLUNs         = 16
	maxSerialLength = 128
)

var ErrInvalidConfiguration = errors.New("scsi: invalid device configuration")

// Identity supplies the fixed-width printable ASCII fields in standard
// INQUIRY data. Values shorter than their field are padded with spaces.
type Identity struct {
	Vendor   string
	Product  string
	Revision string
}

// LUN binds caller-owned media to one sequentially addressed logical unit.
// Serial must be a unique, printable identifier within this device.
type LUN struct {
	Media  Media
	Serial string
}

type sense struct {
	key  byte
	asc  byte
	ascq byte
}

type unit struct {
	media    Media
	geometry Geometry
	writable bool
	serial   [maxSerialLength]byte
	serialN  int
}

type action uint8

const (
	actionNone action = iota
	actionResponse
	actionRead
	actionWrite
	actionSync
	actionModeSelect
)

// Device implements [bot.Commands]. One Device has one sequential command owner.
//
// Its backing [Media] objects must remain valid for the Device's lifetime.
type Device struct {
	vendor   [8]byte
	product  [16]byte
	revision [4]byte
	units    [maxLUNs]unit
	unitN    int
	senses   [256]sense

	active         bool
	currentLUN     uint8
	currentAction  action
	status         bot.Status
	response       [256]byte
	responseN      uint64
	remaining      uint64
	mediaOffset    uint64
	writeFUA       bool
	clearSenseOnOK bool
	parameterHead  [4]byte
	parameterN     uint64
	parameterBad   bool
}

// New constructs a sequential direct-access device. [LUN] numbers are assigned
// by slice order (0 through 15). [Media] and identity strings remain caller-owned
// only through their interfaces/values; no caller buffer or CDB is retained.
func New(identity Identity, luns ...LUN) (*Device, error) {
	if len(luns) == 0 || len(luns) > maxLUNs {
		return nil, ErrInvalidConfiguration
	}
	d := &Device{unitN: len(luns)}
	if !fillASCII(d.vendor[:], identity.Vendor) ||
		!fillASCII(d.product[:], identity.Product) ||
		!fillASCII(d.revision[:], identity.Revision) {
		return nil, ErrInvalidConfiguration
	}
	for i := range luns {
		input := &luns[i]
		if input.Media == nil || !validSerial(input.Serial) {
			return nil, ErrInvalidConfiguration
		}
		for j := 0; j < i; j++ {
			if luns[j].Serial == input.Serial {
				return nil, ErrInvalidConfiguration
			}
		}
		g, err := input.Media.Geometry()
		if err != nil || g.BlockSize == 0 || g.Blocks == 0 ||
			g.Blocks > math.MaxUint64/uint64(g.BlockSize) {
			return nil, ErrInvalidConfiguration
		}
		u := &d.units[i]
		u.media = input.Media
		u.geometry = g
		u.writable = input.Media.Writable()
		u.serialN = copy(u.serial[:], input.Serial)
	}
	return d, nil
}

func fillASCII(dst []byte, value string) bool {
	if value == "" || len(value) > len(dst) || !utf8.ValidString(value) {
		return false
	}
	for i := range dst {
		dst[i] = ' '
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
		dst[i] = value[i]
	}
	return true
}

func validSerial(value string) bool {
	if len(value) == 0 || len(value) > maxSerialLength ||
		!utf8.ValidString(value) {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func (d *Device) Prepare(lun uint8, cdb []byte) (bot.Plan, usb.Code) {
	if d == nil || d.active {
		return bot.Plan{}, usb.InvalidState
	}
	d.resetCommand()
	d.active = true
	d.currentLUN = lun
	d.status = bot.Passed
	if len(cdb) == 0 {
		return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0), usb.OK
	}

	switch cdb[0] {
	case opInquiry:
		return d.prepareInquiry(lun, cdb), usb.OK
	case opReportLUNs:
		return d.prepareReportLUNs(cdb), usb.OK
	case opRequestSense:
		return d.prepareRequestSense(lun, cdb), usb.OK
	}
	if int(lun) >= d.unitN {
		return d.failWithPlan(illegalRequest, ascLUNNotSupported, 0), usb.OK
	}

	switch cdb[0] {
	case opTestUnitReady:
		if !validCDB(cdb, 6) || cdb[1] != 0 || cdb[2] != 0 || cdb[3] != 0 ||
			cdb[4] != 0 ||
			cdb[5] != 0 {
			return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0), usb.OK
		}
		return bot.Plan{}, usb.OK
	case opReadCapacity10:
		return d.prepareReadCapacity10(lun, cdb), usb.OK
	case opRead10:
		return d.prepareReadWrite10(lun, cdb, false), usb.OK
	case opWrite10:
		return d.prepareReadWrite10(lun, cdb, true), usb.OK
	case opSynchronizeCache10:
		return d.prepareSynchronizeCache10(lun, cdb), usb.OK
	case opModeSense6:
		return d.prepareModeSense6(lun, cdb), usb.OK
	case opModeSelect6:
		return d.prepareModeSelect6(cdb), usb.OK
	default:
		return d.failWithPlan(illegalRequest, ascInvalidOpcode, 0), usb.OK
	}
}

func (d *Device) Read(p []byte) (int, usb.Code) {
	if d == nil || !d.active || d.remaining == 0 ||
		(d.currentAction != actionResponse && d.currentAction != actionRead) {
		return 0, usb.InvalidState
	}
	want := len(p)
	if uint64(want) > d.remaining {
		want = int(d.remaining)
	}
	if want == 0 {
		return 0, usb.OK
	}
	if d.currentAction == actionResponse {
		start := int(d.responseN - d.remaining)
		n := copy(p[:want], d.response[start:start+want])
		d.remaining -= uint64(n)
		return n, usb.OK
	}

	u := &d.units[d.currentLUN]
	n, err := u.media.ReadAt(p[:want], d.mediaOffset)
	if n < 0 || n > want {
		return 0, usb.AdapterFault
	}
	d.mediaOffset += uint64(n)
	d.remaining -= uint64(n)
	if err != nil || n != want {
		key, asc := hardwareError, ascInternalTargetFailure
		if errors.Is(err, io.EOF) {
			key, asc = mediumError, ascUnrecoveredRead
		}
		d.failWith(key, asc, 0)
		d.remaining = 0
	}
	return n, usb.OK
}

func (d *Device) Write(p []byte) (int, usb.Code) {
	if d == nil || !d.active ||
		d.currentAction != actionWrite && d.currentAction != actionModeSelect ||
		d.remaining == 0 {
		return 0, usb.InvalidState
	}
	want := len(p)
	if uint64(want) > d.remaining {
		want = int(d.remaining)
	}
	if want == 0 {
		return 0, usb.OK
	}
	if d.currentAction == actionModeSelect {
		for i := 0; i < want; i++ {
			if d.parameterN < uint64(len(d.parameterHead)) {
				d.parameterHead[d.parameterN] = p[i]
			} else {
				d.parameterBad = true
			}
			d.parameterN++
		}
		d.remaining -= uint64(want)
		return want, usb.OK
	}

	u := &d.units[d.currentLUN]
	n, err := u.media.WriteAt(p[:want], d.mediaOffset)
	if n < 0 || n > want {
		return 0, usb.AdapterFault
	}
	d.mediaOffset += uint64(n)
	d.remaining -= uint64(n)
	if err != nil || n != want {
		key, asc, ascq := hardwareError, ascInternalTargetFailure, byte(0)
		if errors.Is(err, ErrReadOnly) {
			key, asc, ascq = dataProtect, ascLogicalUnitSoftwareWriteProtected, ascqLogicalUnitSoftwareWriteProtected
		}
		d.failWith(key, asc, ascq)
		d.remaining = 0
	}
	return n, usb.OK
}

func (d *Device) Finish() (bot.Status, usb.Code) {
	if d == nil || !d.active || d.remaining != 0 {
		return bot.Passed, usb.InvalidState
	}
	switch d.currentAction {
	case actionSync:
		if err := d.units[d.currentLUN].media.Sync(); err != nil {
			d.failWith(hardwareError, ascInternalTargetFailure, 0)
		}
	case actionWrite:
		if d.writeFUA {
			if err := d.units[d.currentLUN].media.Sync(); err != nil {
				d.failWith(hardwareError, ascInternalTargetFailure, 0)
			}
		}
	case actionModeSelect:
		if d.parameterN != 0 &&
			(d.parameterN < 4 || d.parameterBad || d.parameterHead[0] != 0 || d.parameterHead[1] != 0 || d.parameterHead[2] != 0 || d.parameterHead[3] != 0) {
			d.failWith(illegalRequest, ascInvalidParameterList, 0)
		}
	}
	if d.clearSenseOnOK && d.status == bot.Passed {
		d.senses[d.currentLUN] = sense{}
	}
	status := d.status
	d.active = false
	d.currentAction = actionNone
	return status, usb.OK
}

func (d *Device) Abort() usb.Code {
	if d == nil || !d.active {
		return usb.InvalidState
	}
	d.active = false
	d.currentAction = actionNone
	d.remaining = 0
	d.responseN = 0
	d.clearSenseOnOK = false
	d.writeFUA = false
	d.parameterN = 0
	d.parameterBad = false
	return usb.OK
}

func (d *Device) resetCommand() {
	d.active = false
	d.currentAction = actionNone
	d.status = bot.Passed
	d.responseN = 0
	d.remaining = 0
	d.mediaOffset = 0
	d.writeFUA = false
	d.clearSenseOnOK = false
	d.parameterHead = [4]byte{}
	d.parameterN = 0
	d.parameterBad = false
	clear(d.response[:])
}

func (d *Device) fail(s sense) bot.Plan {
	d.failWith(s.key, s.asc, s.ascq)
	return bot.Plan{}
}

func (d *Device) failWith(key, asc, ascq byte) {
	d.senses[d.currentLUN] = sense{key: key, asc: asc, ascq: ascq}
	d.status = bot.Failed
	d.currentAction = actionNone
	d.responseN = 0
	d.remaining = 0
	d.clearSenseOnOK = false
}

func (d *Device) responsePlan(n int, allocation uint64) bot.Plan {
	if uint64(n) > allocation {
		n = int(allocation)
	}
	d.responseN = uint64(n)
	d.remaining = uint64(n)
	if n == 0 {
		d.currentAction = actionNone
		return bot.Plan{}
	}
	d.currentAction = actionResponse
	return bot.Plan{Direction: bot.DataIn, Bytes: uint64(n)}
}

func (d *Device) prepareInquiry(lun uint8, cdb []byte) bot.Plan {
	if !validCDB(cdb, 6) || cdb[1]&^byte(1) != 0 || cdb[5] != 0 {
		return d.fail(sense{illegalRequest, ascInvalidFieldCDB, 0})
	}
	evpd := cdb[1]&1 != 0
	allocation := uint64(binary16(cdb[3:5]))
	page := cdb[2]
	if !evpd {
		if page != 0 {
			return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0)
		}
		if int(lun) >= d.unitN {
			d.response[0] = 0x7f
			d.response[2] = 0
			d.response[3] = 2
			d.response[4] = 31
			return d.responsePlan(36, allocation)
		}
		d.response[0] = 0
		d.response[2] = 5
		d.response[3] = 2
		d.response[4] = 31
		copy(d.response[8:16], d.vendor[:])
		copy(d.response[16:32], d.product[:])
		copy(d.response[32:36], d.revision[:])
		return d.responsePlan(36, allocation)
	}
	if int(lun) >= d.unitN {
		return d.prepareMissingLUNVPD(page, allocation)
	}
	u := &d.units[lun]
	switch page {
	case 0x00:
		d.response[0], d.response[1] = 0, 0
		d.response[2], d.response[3] = 0, 3
		d.response[4], d.response[5], d.response[6] = 0x00, 0x80, 0x83
		return d.responsePlan(7, allocation)
	case 0x80:
		d.response[0], d.response[1] = 0, 0x80
		d.response[2], d.response[3] = 0, byte(u.serialN)
		copy(d.response[4:], u.serial[:u.serialN])
		return d.responsePlan(4+u.serialN, allocation)
	case 0x83:
		// One T10 vendor-ID designator: eight vendor bytes plus the LUN serial.
		d.response[0], d.response[1] = 0, 0x83
		d.response[4] = 0x02 // ASCII code set
		d.response[5] = 0x01 // logical-unit association, T10 vendor-ID type
		d.response[7] = byte(8 + u.serialN)
		copy(d.response[8:16], d.vendor[:])
		copy(d.response[16:], u.serial[:u.serialN])
		pageLength := 4 + 8 + u.serialN
		d.response[2], d.response[3] = byte(pageLength>>8), byte(pageLength)
		return d.responsePlan(4+pageLength, allocation)
	default:
		return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0)
	}
}

func (d *Device) prepareMissingLUNVPD(page byte, allocation uint64) bot.Plan {
	d.response[0] = 0x7f
	d.response[1] = page
	switch page {
	case 0x00:
		d.response[2], d.response[3] = 0, 3
		d.response[4], d.response[5], d.response[6] = 0, 0x80, 0x83
		return d.responsePlan(7, allocation)
	case 0x80, 0x83:
		d.response[2], d.response[3] = 0, 0
		return d.responsePlan(4, allocation)
	default:
		return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0)
	}
}

func (d *Device) prepareReportLUNs(cdb []byte) bot.Plan {
	if !validCDB(cdb, 12) || cdb[1] != 0 || cdb[2] > 2 || cdb[3] != 0 ||
		cdb[4] != 0 ||
		cdb[5] != 0 ||
		cdb[10] != 0 ||
		cdb[11] != 0 {
		return d.fail(sense{illegalRequest, ascInvalidFieldCDB, 0})
	}
	allocation := uint64(binary32(cdb[6:10]))
	count := 0
	if cdb[2] != 1 {
		count = d.unitN
	}
	listLength := count * 8
	d.response[0] = byte(listLength >> 24)
	d.response[1] = byte(listLength >> 16)
	d.response[2] = byte(listLength >> 8)
	d.response[3] = byte(listLength)
	for i := 0; i < count; i++ {
		// Flat-space addressing: the two high bits of byte 0 are 01b.
		entry := 8 + i*8
		d.response[entry] = 0x40 | byte(i>>8)
		d.response[entry+1] = byte(i)
	}
	return d.responsePlan(8+listLength, allocation)
}

func (d *Device) prepareRequestSense(lun uint8, cdb []byte) bot.Plan {
	if !validCDB(cdb, 6) || cdb[1]&^byte(0) != 0 || cdb[2] != 0 ||
		cdb[3] != 0 ||
		cdb[5] != 0 {
		return d.fail(sense{illegalRequest, ascInvalidFieldCDB, 0})
	}
	s := d.senses[lun]
	d.response[0] = 0x70
	d.response[2] = s.key
	d.response[7] = 10
	d.response[12] = s.asc
	d.response[13] = s.ascq
	d.clearSenseOnOK = true
	return d.responsePlan(18, uint64(cdb[4]))
}

func (d *Device) prepareReadCapacity10(lun uint8, cdb []byte) bot.Plan {
	if !validCDB(cdb, 10) || cdb[1] != 0 || cdb[2] != 0 || cdb[3] != 0 ||
		cdb[4] != 0 ||
		cdb[5] != 0 ||
		cdb[6] != 0 ||
		cdb[7] != 0 ||
		cdb[8] != 0 ||
		cdb[9] != 0 {
		return d.fail(sense{illegalRequest, ascInvalidFieldCDB, 0})
	}
	last := d.units[lun].geometry.Blocks - 1
	if last > math.MaxUint32 {
		last = math.MaxUint32
	}
	d.response[0] = byte(last >> 24)
	d.response[1] = byte(last >> 16)
	d.response[2] = byte(last >> 8)
	d.response[3] = byte(last)
	blockSize := d.units[lun].geometry.BlockSize
	d.response[4] = byte(blockSize >> 24)
	d.response[5] = byte(blockSize >> 16)
	d.response[6] = byte(blockSize >> 8)
	d.response[7] = byte(blockSize)
	return d.responsePlan(8, 8)
}

func (d *Device) prepareReadWrite10(
	lun uint8,
	cdb []byte,
	write bool,
) bot.Plan {
	if !validCDB(cdb, 10) || cdb[1]&0xE5 != 0 || cdb[6]&0xE0 != 0 ||
		cdb[9] != 0 {
		return d.fail(sense{illegalRequest, ascInvalidFieldCDB, 0})
	}
	// READ(10) FUA/FUA_NV cannot be guaranteed by the Media contract. WRITE(10)
	// FUA is implemented by syncing on Finish; FUA_NV is not supported.
	if write {
		if cdb[1]&0x02 != 0 {
			return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0)
		}
	} else if cdb[1]&0x0a != 0 {
		return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0)
	}
	if cdb[6]&0x1f != 0 {
		return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0)
	}
	lba := uint64(binary32(cdb[2:6]))
	blocks := uint64(binary16(cdb[7:9]))
	u := &d.units[lun]
	if lba > u.geometry.Blocks || blocks > u.geometry.Blocks-lba {
		return d.failWithPlan(illegalRequest, ascLBAOutOfRange, 0)
	}
	if write && !u.writable {
		return d.failWithPlan(
			dataProtect,
			ascLogicalUnitSoftwareWriteProtected,
			ascqLogicalUnitSoftwareWriteProtected,
		)
	}
	d.remaining = blocks * uint64(u.geometry.BlockSize)
	d.mediaOffset = lba * uint64(u.geometry.BlockSize)
	if d.remaining == 0 {
		d.currentAction = actionNone
		return bot.Plan{}
	}
	if write {
		d.currentAction = actionWrite
		d.writeFUA = cdb[1]&0x08 != 0
		return bot.Plan{Direction: bot.DataOut, Bytes: d.remaining}
	}
	d.currentAction = actionRead
	return bot.Plan{Direction: bot.DataIn, Bytes: d.remaining}
}

func (d *Device) prepareSynchronizeCache10(lun uint8, cdb []byte) bot.Plan {
	if !validCDB(cdb, 10) || cdb[1]&^byte(0x04) != 0 || cdb[6]&0xe0 != 0 ||
		cdb[9] != 0 {
		return d.fail(sense{illegalRequest, ascInvalidFieldCDB, 0})
	}
	if cdb[1]&0x02 != 0 || cdb[1]&0x01 != 0 || cdb[6]&0x1f != 0 {
		return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0)
	}
	lba := uint64(binary32(cdb[2:6]))
	blocks := uint64(binary16(cdb[7:9]))
	g := d.units[lun].geometry
	if lba > g.Blocks || blocks != 0 && blocks > g.Blocks-lba {
		return d.failWithPlan(illegalRequest, ascLBAOutOfRange, 0)
	}
	d.currentAction = actionSync
	return bot.Plan{}
}

func (d *Device) prepareModeSense6(lun uint8, cdb []byte) bot.Plan {
	if !validCDB(cdb, 6) || cdb[1]&^byte(0x08) != 0 || cdb[3] != 0 ||
		cdb[5] != 0 {
		return d.fail(sense{illegalRequest, ascInvalidFieldCDB, 0})
	}
	page := cdb[2] & 0x3f
	if page != 0x3f {
		return d.failWithPlan(illegalRequest, ascInvalidFieldCDB, 0)
	}
	d.response[0] = 3 // mode data length (four-byte header, no block descriptors/pages)
	d.response[1] = 0 // direct-access medium type
	if !d.units[lun].writable {
		d.response[2] = 0x80 // write-protect status
	}
	d.response[3] = 0
	return d.responsePlan(4, uint64(cdb[4]))
}

func (d *Device) prepareModeSelect6(cdb []byte) bot.Plan {
	if !validCDB(cdb, 6) || cdb[1]&^byte(0x11) != 0 || cdb[2] != 0 ||
		cdb[3] != 0 ||
		cdb[5] != 0 ||
		cdb[1]&0x10 == 0 ||
		cdb[1]&1 != 0 {
		return d.fail(sense{illegalRequest, ascInvalidFieldCDB, 0})
	}
	d.currentAction = actionModeSelect
	d.remaining = uint64(cdb[4])
	if d.remaining == 0 {
		return bot.Plan{}
	}
	return bot.Plan{Direction: bot.DataOut, Bytes: d.remaining}
}

func (d *Device) failWithPlan(key, asc, ascq byte) bot.Plan {
	d.failWith(key, asc, ascq)
	return bot.Plan{}
}

func validCDB(cdb []byte, n int) bool { return len(cdb) == n }

func binary16(p []byte) uint16 { return uint16(p[0])<<8 | uint16(p[1]) }
func binary32(p []byte) uint32 {
	return uint32(p[0])<<24 | uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(p[3])
}

const (
	opTestUnitReady      byte = 0x00
	opRequestSense       byte = 0x03
	opInquiry            byte = 0x12
	opModeSelect6        byte = 0x15
	opModeSense6         byte = 0x1a
	opReadCapacity10     byte = 0x25
	opRead10             byte = 0x28
	opWrite10            byte = 0x2a
	opSynchronizeCache10 byte = 0x35
	opReportLUNs         byte = 0xa0

	illegalRequest byte = 0x05
	dataProtect    byte = 0x07
	mediumError    byte = 0x03
	hardwareError  byte = 0x04

	ascInvalidOpcode                      byte = 0x20
	ascLBAOutOfRange                      byte = 0x21
	ascInvalidFieldCDB                    byte = 0x24
	ascLUNNotSupported                    byte = 0x25
	ascInvalidParameterList               byte = 0x26
	ascLogicalUnitSoftwareWriteProtected  byte = 0x27
	ascUnrecoveredRead                    byte = 0x11
	ascInternalTargetFailure              byte = 0x44
	ascqLogicalUnitSoftwareWriteProtected byte = 0x02
)
