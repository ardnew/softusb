package scsi

import (
	"errors"
	"io"
	"math"
	"testing"

	"github.com/ardnew/softusb/class/bot"
	"github.com/ardnew/softusb/usb"
)

func testDevice(t *testing.T, media ...Media) *Device {
	t.Helper()
	luns := make([]LUN, len(media))
	for i := range media {
		luns[i] = LUN{
			Media:  media[i],
			Serial: []string{"SERIAL-A", "SERIAL-B", "SERIAL-C"}[i],
		}
	}
	d, err := New(
		Identity{Vendor: "SOFTUSB", Product: "BLOCK DEVICE", Revision: "0001"},
		luns...,
	)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func runIn(
	t *testing.T,
	d *Device,
	lun uint8,
	cdb []byte,
) ([]byte, bot.Status) {
	t.Helper()
	plan, code := d.Prepare(lun, cdb)
	if code != usb.OK {
		t.Fatalf("Prepare: %v", code)
	}
	if plan.Direction != bot.DataIn && plan.Bytes != 0 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	data := make([]byte, int(plan.Bytes))
	for off := 0; off < len(data); {
		var chunk [7]byte
		want := len(data) - off
		if want > len(chunk) {
			want = len(chunk)
		}
		n, c := d.Read(chunk[:want])
		if c != usb.OK {
			t.Fatalf("Read: %v", c)
		}
		copy(data[off:off+n], chunk[:n])
		off += n
		if n < want {
			break
		}
	}
	status, code := d.Finish()
	if code != usb.OK {
		t.Fatalf("Finish: %v", code)
	}
	return data, status
}

func runNoData(t *testing.T, d *Device, lun uint8, cdb []byte) bot.Status {
	t.Helper()
	plan, code := d.Prepare(lun, cdb)
	if code != usb.OK {
		t.Fatalf("Prepare: %v", code)
	}
	if plan.Bytes != 0 || plan.Direction != bot.DataNone {
		t.Fatalf("unexpected no-data plan: %+v", plan)
	}
	status, code := d.Finish()
	if code != usb.OK {
		t.Fatalf("Finish: %v", code)
	}
	return status
}

func cdbReadWrite(op byte, lba uint32, blocks uint16) []byte {
	return []byte{
		op,
		0,
		byte(lba >> 24),
		byte(lba >> 16),
		byte(lba >> 8),
		byte(lba),
		0,
		byte(blocks >> 8),
		byte(blocks),
		0,
	}
}

func requestSense(t *testing.T, d *Device, lun uint8) []byte {
	t.Helper()
	data, status := runIn(t, d, lun, []byte{opRequestSense, 0, 0, 0, 18, 0})
	if status != bot.Passed {
		t.Fatalf("REQUEST SENSE status %v", status)
	}
	return data
}

func TestInquirySupportedVPDAndReportLUNs(t *testing.T) {
	a, err := NewMemoryMedia(make([]byte, 1024), DefaultBlockSize)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewMemoryMedia(make([]byte, 1024), DefaultBlockSize)
	if err != nil {
		t.Fatal(err)
	}
	d := testDevice(t, a, b)

	standard, status := runIn(t, d, 0, []byte{opInquiry, 0, 0, 0, 36, 0})
	if status != bot.Passed || len(standard) != 36 {
		t.Fatalf("standard inquiry: status=%v length=%d", status, len(standard))
	}
	if standard[0] != 0 || standard[2] != 5 || standard[3] != 2 ||
		standard[4] != 31 ||
		string(standard[8:16]) != "SOFTUSB " ||
		string(standard[32:36]) != "0001" {
		t.Fatalf("unexpected standard INQUIRY data: % x", standard)
	}

	pages, status := runIn(t, d, 0, []byte{opInquiry, 1, 0, 0, 7, 0})
	if status != bot.Passed || len(pages) != 7 || pages[0] != 0 ||
		pages[1] != 0 ||
		pages[3] != 3 ||
		pages[4] != 0 ||
		pages[5] != 0x80 ||
		pages[6] != 0x83 {
		t.Fatalf("supported-page response: status=%v data=% x", status, pages)
	}

	id, status := runIn(t, d, 0, []byte{opInquiry, 1, 0x83, 0, 32, 0})
	if status != bot.Passed || len(id) != 24 || id[1] != 0x83 || id[4] != 2 ||
		id[5] != 1 ||
		id[7] != 16 ||
		string(id[8:16]) != "SOFTUSB " ||
		string(id[16:24]) != "SERIAL-A" {
		t.Fatalf("device-identification page: status=%v data=% x", status, id)
	}

	serial, status := runIn(t, d, 1, []byte{opInquiry, 1, 0x80, 0, 12, 0})
	if status != bot.Passed || len(serial) != 12 || serial[1] != 0x80 ||
		serial[3] != 8 ||
		string(serial[4:]) != "SERIAL-B" {
		t.Fatalf("unit-serial page: status=%v data=% x", status, serial)
	}

	luns, status := runIn(
		t,
		d,
		0,
		[]byte{opReportLUNs, 0, 0, 0, 0, 0, 0, 0, 0, 24, 0, 0},
	)
	if status != bot.Passed || len(luns) != 24 || luns[3] != 16 ||
		luns[8] != 0x40 ||
		luns[9] != 0 ||
		luns[16] != 0x40 ||
		luns[17] != 1 {
		t.Fatalf("REPORT LUNS: status=%v data=% x", status, luns)
	}
	wellKnown, status := runIn(
		t,
		d,
		0,
		[]byte{opReportLUNs, 0, 1, 0, 0, 0, 0, 0, 0, 24, 0, 0},
	)
	if status != bot.Passed || len(wellKnown) != 8 || wellKnown[3] != 0 {
		t.Fatalf(
			"REPORT LUNS well-known: status=%v data=% x",
			status,
			wellKnown,
		)
	}
	if status := runNoData(
		t,
		d,
		0,
		[]byte{opReportLUNs, 0, 0, 1, 0, 0, 0, 0, 0, 24, 0, 0},
	); status != bot.Failed {
		t.Fatalf("REPORT LUNS reserved byte 3: status=%v want Failed", status)
	}
	sense := requestSense(t, d, 0)
	if sense[2]&0x0f != illegalRequest || sense[12] != ascInvalidFieldCDB {
		t.Fatalf("REPORT LUNS reserved byte 3 sense: % x", sense)
	}
}

func TestBlockCommandsAndReadOnlySense(t *testing.T) {
	backing := make([]byte, 1024)
	writable, err := NewWritableMemoryMedia(backing, DefaultBlockSize)
	if err != nil {
		t.Fatal(err)
	}
	readonly, err := NewMemoryMedia(make([]byte, 1024), DefaultBlockSize)
	if err != nil {
		t.Fatal(err)
	}
	d := testDevice(t, writable, readonly)

	capacity, status := runIn(
		t,
		d,
		0,
		[]byte{opReadCapacity10, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	)
	if status != bot.Passed || len(capacity) != 8 || capacity[3] != 1 ||
		capacity[4] != 0 ||
		capacity[5] != 0 ||
		capacity[6] != 2 ||
		capacity[7] != 0 {
		t.Fatalf("READ CAPACITY(10): status=%v data=% x", status, capacity)
	}

	mode, status := runIn(t, d, 1, []byte{opModeSense6, 0, 0x3f, 0, 4, 0})
	if status != bot.Passed || len(mode) != 4 || mode[0] != 3 ||
		mode[2] != 0x80 ||
		mode[3] != 0 {
		t.Fatalf(
			"MODE SENSE(6) read-only header: status=%v data=% x",
			status,
			mode,
		)
	}

	payload := make([]byte, DefaultBlockSize)
	for i := range payload {
		payload[i] = byte(i)
	}
	plan, code := d.Prepare(0, cdbReadWrite(opWrite10, 1, 1))
	if code != usb.OK || plan.Direction != bot.DataOut ||
		plan.Bytes != uint64(DefaultBlockSize) {
		t.Fatalf("WRITE(10) plan=%+v code=%v", plan, code)
	}
	if n, c := d.Write(payload); c != usb.OK || n != len(payload) {
		t.Fatalf("WRITE(10) data n=%d code=%v", n, c)
	}
	if status, c := d.Finish(); c != usb.OK || status != bot.Passed {
		t.Fatalf("WRITE(10) finish status=%v code=%v", status, c)
	}
	if string(backing[DefaultBlockSize:]) != string(payload) {
		t.Fatal("WRITE(10) did not update caller-owned memory")
	}

	read, status := runIn(t, d, 0, cdbReadWrite(opRead10, 1, 1))
	if status != bot.Passed || string(read) != string(payload) {
		t.Fatalf("READ(10) status=%v; returned data differs", status)
	}
	if status := runNoData(
		t,
		d,
		0,
		makeCDB10(opSynchronizeCache10),
	); status != bot.Passed {
		t.Fatalf("SYNCHRONIZE CACHE(10): %v", status)
	}

	if status := runNoData(
		t,
		d,
		1,
		cdbReadWrite(opWrite10, 0, 1),
	); status != bot.Failed {
		t.Fatalf("read-only WRITE(10) status=%v", status)
	}
	senseData := requestSense(t, d, 1)
	if senseData[2] != dataProtect ||
		senseData[12] != ascLogicalUnitSoftwareWriteProtected ||
		senseData[13] != ascqLogicalUnitSoftwareWriteProtected {
		t.Fatalf("read-only sense data=% x", senseData)
	}
	cleared := requestSense(t, d, 1)
	if cleared[2] != 0 || cleared[12] != 0 || cleared[13] != 0 {
		t.Fatalf("REQUEST SENSE did not clear stored sense: % x", cleared)
	}
}

func TestUnsupportedOpcodeFieldsAndLUNSense(t *testing.T) {
	media, err := NewMemoryMedia(make([]byte, 1024), DefaultBlockSize)
	if err != nil {
		t.Fatal(err)
	}
	d := testDevice(t, media)

	if status := runNoData(t, d, 0, []byte{0xff}); status != bot.Failed {
		t.Fatalf("unsupported opcode status=%v", status)
	}
	s := requestSense(t, d, 0)
	if s[2] != illegalRequest || s[12] != ascInvalidOpcode || s[13] != 0 {
		t.Fatalf("unsupported-opcode sense=% x", s)
	}

	// A reserved INQUIRY field is a SCSI command failure, never a transport
	// stall.
	if status := runNoData(
		t,
		d,
		0,
		[]byte{opInquiry, 0, 1, 0, 36, 0},
	); status != bot.Failed {
		t.Fatalf("invalid INQUIRY field status=%v", status)
	}
	s = requestSense(t, d, 0)
	if s[2] != illegalRequest || s[12] != ascInvalidFieldCDB {
		t.Fatalf("invalid-field sense=% x", s)
	}

	// INQUIRY for a missing LUN reports the no-device qualifier; other commands
	// report and retain per-addressed-LUN sense until REQUEST SENSE completes.
	missing, status := runIn(t, d, 1, []byte{opInquiry, 0, 0, 0, 36, 0})
	if status != bot.Passed || missing[0] != 0x7f {
		t.Fatalf("missing-LUN INQUIRY status=%v data=% x", status, missing)
	}
	if status := runNoData(
		t,
		d,
		1,
		[]byte{opTestUnitReady, 0, 0, 0, 0, 0},
	); status != bot.Failed {
		t.Fatalf("unsupported LUN TUR status=%v", status)
	}
	missingSense := requestSense(t, d, 1)
	if missingSense[2] != illegalRequest ||
		missingSense[12] != ascLUNNotSupported {
		t.Fatalf("unsupported-LUN sense=% x", missingSense)
	}
	if _, status := runIn(
		t,
		d,
		7,
		[]byte{opReportLUNs, 0, 0, 0, 0, 0, 0, 0, 0, 24, 0, 0},
	); status != bot.Passed {
		t.Fatalf("REPORT LUNS on an unsupported LUN status=%v", status)
	}
}

func TestRangeTransferBoundsAndPrepareHasNoMediaIO(t *testing.T) {
	media := &countingMedia{
		data:     make([]byte, 1024),
		geometry: Geometry{BlockSize: 512, Blocks: 2},
		writable: true,
	}
	d := testDevice(t, media)
	plan, code := d.Prepare(0, cdbReadWrite(opRead10, 2, 1))
	if code != usb.OK || plan.Direction != bot.DataNone {
		t.Fatalf("out-of-range READ(10) plan=%+v code=%v", plan, code)
	}
	if media.reads != 0 || media.writes != 0 || media.syncs != 0 ||
		media.geometries != 1 {
		t.Fatalf(
			"Prepare touched media: reads=%d writes=%d syncs=%d geometry=%d",
			media.reads,
			media.writes,
			media.syncs,
			media.geometries,
		)
	}
	if status, c := d.Finish(); c != usb.OK || status != bot.Failed {
		t.Fatalf("out-of-range READ(10) status=%v code=%v", status, c)
	}
	s := requestSense(t, d, 0)
	if s[2] != illegalRequest || s[12] != ascLBAOutOfRange {
		t.Fatalf("out-of-range sense=% x", s)
	}

	large := &countingMedia{
		geometry: Geometry{BlockSize: 512, Blocks: math.MaxUint64 / 512},
		writable: false,
	}
	largeDevice := testDevice(t, large)
	plan, code = largeDevice.Prepare(
		0,
		cdbReadWrite(opRead10, math.MaxUint32-1, math.MaxUint16),
	)
	want := uint64(math.MaxUint16) * 512
	if code != usb.OK || plan.Direction != bot.DataIn || plan.Bytes != want {
		t.Fatalf("large READ(10) plan=%+v code=%v want=%d", plan, code, want)
	}
	if large.reads != 0 {
		t.Fatalf("Prepare performed %d reads", large.reads)
	}
	if code := largeDevice.Abort(); code != usb.OK {
		t.Fatalf("Abort: %v", code)
	}
}

func TestPartialMediaErrorsAndAbortPreserveSense(t *testing.T) {
	readMedia := &faultMedia{
		data:      make([]byte, 512),
		geometry:  Geometry{BlockSize: 512, Blocks: 1},
		readLimit: 64,
		readErr:   io.EOF,
	}
	d := testDevice(t, readMedia)
	plan, code := d.Prepare(0, cdbReadWrite(opRead10, 0, 1))
	if code != usb.OK || plan.Bytes != 512 {
		t.Fatalf("READ(10) plan=%+v code=%v", plan, code)
	}
	var buf [128]byte
	n, code := d.Read(buf[:])
	if code != usb.OK || n != 64 {
		t.Fatalf("partial READ(10) n=%d code=%v", n, code)
	}
	if status, c := d.Finish(); c != usb.OK || status != bot.Failed {
		t.Fatalf("failed READ(10) status=%v code=%v", status, c)
	}
	readSense := requestSense(t, d, 0)
	if readSense[2] != mediumError || readSense[12] != ascUnrecoveredRead {
		t.Fatalf("read-error sense=% x", readSense)
	}

	if status := runNoData(t, d, 0, []byte{0xfe}); status != bot.Failed {
		t.Fatalf("fresh sense setup status=%v", status)
	}
	// Abort during REQUEST SENSE must not consume the stored sense.
	if _, code := d.Prepare(
		0,
		[]byte{opRequestSense, 0, 0, 0, 18, 0},
	); code != usb.OK {
		t.Fatal(code)
	}
	if n, code := d.Read(buf[:3]); code != usb.OK || n != 3 {
		t.Fatalf("partial REQUEST SENSE n=%d code=%v", n, code)
	}
	if code := d.Abort(); code != usb.OK {
		t.Fatal(code)
	}
	readSense = requestSense(t, d, 0)
	if readSense[2] != illegalRequest || readSense[12] != ascInvalidOpcode {
		t.Fatalf("Abort cleared sense: % x", readSense)
	}

	writeMedia := &faultMedia{
		data:       make([]byte, 512),
		geometry:   Geometry{BlockSize: 512, Blocks: 1},
		writable:   true,
		writeLimit: 32,
		writeErr:   io.ErrShortWrite,
	}
	writeDevice := testDevice(t, writeMedia)
	plan, code = writeDevice.Prepare(0, cdbReadWrite(opWrite10, 0, 1))
	if code != usb.OK || plan.Bytes != 512 {
		t.Fatalf("WRITE(10) plan=%+v code=%v", plan, code)
	}
	payload := make([]byte, 512)
	for i := range payload {
		payload[i] = 0xa5
	}
	if n, code := writeDevice.Write(payload); code != usb.OK || n != 32 {
		t.Fatalf("partial WRITE(10) n=%d code=%v", n, code)
	}
	if status, code := writeDevice.Finish(); code != usb.OK ||
		status != bot.Failed {
		t.Fatalf("failed WRITE(10) status=%v code=%v", status, code)
	}
	for _, b := range writeMedia.data[:32] {
		if b != 0xa5 {
			t.Fatal("partial write progress was not preserved")
		}
	}
	writeSense := requestSense(t, writeDevice, 0)
	if writeSense[2] != hardwareError ||
		writeSense[12] != ascInternalTargetFailure {
		t.Fatalf("write-error sense=% x", writeSense)
	}
}

func TestSyncFailureReturnsSCSISense(t *testing.T) {
	media := &faultMedia{
		data:     make([]byte, 512),
		geometry: Geometry{BlockSize: 512, Blocks: 1},
		writable: true,
		syncErr:  errors.New("sync failure"),
	}
	d := testDevice(t, media)
	if status := runNoData(
		t,
		d,
		0,
		makeCDB10(opSynchronizeCache10),
	); status != bot.Failed {
		t.Fatalf("SYNCHRONIZE CACHE(10) status=%v", status)
	}
	if media.syncs != 1 {
		t.Fatalf("Sync calls=%d", media.syncs)
	}
	s := requestSense(t, d, 0)
	if s[2] != hardwareError || s[12] != ascInternalTargetFailure {
		t.Fatalf("sync-error sense=% x", s)
	}
}

func TestReadOnlyMemoryAndInvalidGeometry(t *testing.T) {
	backing := make([]byte, 512)
	readOnly, err := NewMemoryMedia(backing, DefaultBlockSize)
	if err != nil {
		t.Fatal(err)
	}
	if readOnly.Writable() {
		t.Fatal("default memory media unexpectedly writable")
	}
	if n, err := readOnly.WriteAt(
		[]byte{1},
		0,
	); n != 0 ||
		!errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only WriteAt n=%d err=%v", n, err)
	}
	if _, err := NewMemoryMedia(
		make([]byte, 513),
		DefaultBlockSize,
	); !errors.Is(
		err,
		ErrInvalidGeometry,
	) {
		t.Fatalf("misaligned media accepted: %v", err)
	}
}

type countingMedia struct {
	data       []byte
	geometry   Geometry
	writable   bool
	geometries int
	reads      int
	writes     int
	syncs      int
}

func (m *countingMedia) Geometry() (Geometry, error) { m.geometries++; return m.geometry, nil }
func (m *countingMedia) Writable() bool              { return m.writable }
func (m *countingMedia) ReadAt(p []byte, off uint64) (int, error) {
	m.reads++
	return copy(p, m.data[int(off):]), nil
}

func (m *countingMedia) WriteAt(p []byte, off uint64) (int, error) {
	m.writes++
	return copy(m.data[int(off):], p), nil
}
func (m *countingMedia) Sync() error { m.syncs++; return nil }

type faultMedia struct {
	data       []byte
	geometry   Geometry
	writable   bool
	readLimit  int
	writeLimit int
	readErr    error
	writeErr   error
	syncErr    error
	syncs      int
}

func (m *faultMedia) Geometry() (Geometry, error) { return m.geometry, nil }
func (m *faultMedia) Writable() bool              { return m.writable }
func (m *faultMedia) ReadAt(p []byte, off uint64) (int, error) {
	if m.readLimit > 0 && m.readLimit < len(p) {
		return copy(p[:m.readLimit], m.data[int(off):]), m.readErr
	}
	return copy(p, m.data[int(off):]), m.readErr
}

func (m *faultMedia) WriteAt(p []byte, off uint64) (int, error) {
	n := len(p)
	if m.writeLimit > 0 && m.writeLimit < n {
		n = m.writeLimit
	}
	copied := copy(m.data[int(off):], p[:n])
	if copied != len(p) {
		return copied, m.writeErr
	}
	return copied, m.writeErr
}
func (m *faultMedia) Sync() error { m.syncs++; return m.syncErr }

func makeCDB10(op byte) []byte { return []byte{op, 0, 0, 0, 0, 0, 0, 0, 0, 0} }
