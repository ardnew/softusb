package sim

import (
	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

// Harness owns all portable/native simulator storage. Initialize once before
// Cycle, or call Run for the complete qualification scenario. It must not be
// copied after initialization. No simulator result is physical USB evidence.
type Harness struct {
	State          host.State
	Pool           usb.Pool
	Native         Controller
	Runtime        host.Runtime
	attachments    [3]host.AttachmentRecord
	interfaces     [4]host.InterfaceRecord
	endpoints      [4]host.EndpointRecord
	slots          [2]usb.RequestSlot
	completions    [1]usb.CompletionRecord
	packets        [2]usb.PacketResult
	events         [4]Event
	nativeRequests [2]NativeRequest
	descriptor     [57]byte
	second         [57]byte
	device         [18]byte
	configurations [2][]byte
	localized      [2]usb.LocalizedString
	languages      [6]byte
	english        [4]byte
	japanese       [6]byte
	image          usb.Image
	view           usb.ConfigView
	buffer         [16]byte
	other          [16]byte
	payload        [3]byte
	packetInput    [2]usb.PacketResult
	packetOutput   [2]usb.PacketResult
	attachment     usb.AttachmentID
	endpoint       usb.EndpointID
	checks         uint32
	Stage          string
}

func (h *Harness) expect(
	got, want usb.Code,
) bool {
	h.checks++
	return got == want
}

func (h *Harness) initialize() usb.Code {
	h.descriptor = [57]byte{
		9,
		2,
		57,
		0,
		2,
		7,
		0,
		128,
		50,
		9,
		4,
		0,
		0,
		1,
		255,
		0,
		0,
		0,
		7,
		5,
		0x81,
		2,
		64,
		0,
		0,
		9,
		4,
		0,
		1,
		1,
		255,
		0,
		0,
		0,
		7,
		5,
		0x82,
		1,
		64,
		0,
		1,
		9,
		4,
		1,
		0,
		1,
		255,
		0,
		0,
		0,
		7,
		5,
		3,
		2,
		64,
		0,
		0,
	}
	h.second = h.descriptor
	h.second[5] = 9
	h.configurations = [2][]byte{h.descriptor[:], h.second[:]}
	d := usb.DeviceDescriptor{
		USB:               0x0200,
		MaxPacketSize0:    64,
		NumConfigurations: 2,
		Product:           1,
	}
	if c := d.MarshalTo(h.device[:]); c != usb.OK {
		return c
	}
	h.languages = [6]byte{6, 3, 9, 4, 17, 4}
	h.english = [4]byte{4, 3, 'A', 0}
	h.japanese = [6]byte{6, 3, 0x3d, 0xd8, 0x80, 0xde}
	h.localized = [2]usb.LocalizedString{
		{Index: 1, Language: 0x0409, Data: h.english[:]},
		{Index: 1, Language: 0x0411, Data: h.japanese[:]},
	}
	h.image = usb.Image{
		Speed:          usb.Full,
		Device:         h.device[:],
		Configurations: h.configurations[:],
		Languages:      h.languages[:],
		Strings:        h.localized[:],
	}
	if c := h.image.Validate(); c != usb.OK {
		return c
	}
	v, c := h.image.Configuration(0, false)
	if c != usb.OK {
		return c
	}
	h.view = v
	if c = h.State.Init(
		h.attachments[:],
		h.interfaces[:],
		h.endpoints[:],
	); c != usb.OK {
		return c
	}
	if c = h.Pool.Init(
		h.slots[:],
		h.completions[:],
		h.packets[:],
		1,
		32,
	); c != usb.OK {
		return c
	}
	h.Native = Controller{
		Pool:     &h.Pool,
		Events:   h.events[:],
		Requests: h.nativeRequests[:],
	}
	h.Runtime = host.Runtime{State: &h.State, Pool: &h.Pool, Driver: &h.Native}
	return usb.OK
}

func (h *Harness) bind(id usb.AttachmentID) (usb.EndpointID, usb.Code) {
	if c := h.State.ObserveConfiguration(id, 7); c != usb.OK {
		return usb.EndpointID{}, c
	}
	claim, c := h.State.ObserveClaim(id, h.view, 0, 0)
	if c != usb.OK {
		return usb.EndpointID{}, c
	}
	return h.State.Bind(claim, h.view, 0x81)
}

// Run exercises topology/admission plus submission, cancellation, retirement,
// handback, stale generations, detach/reuse, stopped consumers and teardown.
func (h *Harness) Run() (uint32, usb.Code) {
	h.Stage = "initialization"
	h.checks = 0
	if c := h.initialize(); c != usb.OK {
		return h.checks, c
	}
	h.Stage = "wire and admission"
	v, c := h.image.Configuration(1, false)
	if !h.expect(c, usb.OK) || v.Value() != 9 {
		return h.checks, usb.AdapterFault
	}
	var runes [2]rune
	data, c := h.image.String(1, 0x0411)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	n, c := usb.DecodeStringUTF16(data, runes[:])
	if !h.expect(c, usb.OK) || n != 1 || runes[0] != 0x1f680 {
		return h.checks, usb.AdapterFault
	}
	if _, c = usb.ParseConfig(
		h.descriptor[:20],
		usb.Full,
	); !h.expect(
		c,
		usb.ShortBuffer,
	) {
		return h.checks, usb.AdapterFault
	}
	caps := usb.Capabilities{
		Mode:              usb.ManagedFunction,
		Speeds:            1 << usb.Full,
		Transfers:         1<<usb.Bulk | 1<<usb.Isochronous,
		Configurations:    usb.AnyConfiguration,
		AlternateSettings: true,
		MaxInterfaces:     2,
		MaxIN:             1,
		MaxOUT:            1,
		MaxEndpointNumber: 7,
		Control:           usb.DelayNoDataStatus,
		Cancel:            usb.CancelPipe,
	}
	need := usb.Admission{Mode: usb.ManagedFunction, Speed: usb.Full}
	if !h.expect(usb.AdmitConfig(h.descriptor[:], caps, need), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	caps.AlternateSettings = false
	if !h.expect(
		usb.AdmitConfig(h.descriptor[:], caps, need),
		usb.Unsupported,
	) {
		return h.checks, usb.AdapterFault
	}
	caps.AlternateSettings = true
	need.Control = usb.RejectOUTBeforeStatus
	if !h.expect(
		usb.AdmitConfig(h.descriptor[:], caps, need),
		usb.Unsupported,
	) {
		return h.checks, usb.AdapterFault
	}
	h.Stage = "attachments and alternates"
	h.attachment, c = h.State.Attach(1, 3, usb.Full)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	other, c := h.State.Attach(2, 3, usb.Full)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if _, c = h.State.Attach(1, 3, usb.Full); !h.expect(c, usb.Busy) {
		return h.checks, usb.AdapterFault
	}
	h.endpoint, c = h.bind(h.attachment)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if c = h.State.ObserveConfiguration(other, 7); c != usb.OK {
		return h.checks, c
	}
	claim, c := h.State.ObserveClaim(other, h.view, 0, 0)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	old, c := h.State.Bind(claim, h.view, 0x81)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	claim, c = h.State.ObserveAlternate(claim, h.view, 1)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if !h.expect(h.State.ValidateEndpoint(old), usb.Stale) ||
		!h.expect(h.State.ValidateEndpoint(h.endpoint), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	iso, c := h.State.Bind(claim, h.view, 0x82)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	h.Stage = "packet result reservation"
	packetToken, c := h.Runtime.Submit(iso, h.other[:], 2)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	h.packetInput = [2]usb.PacketResult{
		{Bytes: 2, Status: usb.OK},
		{Bytes: 1, Status: usb.IOFailure, Cause: -71},
	}
	if !h.expect(
		h.Native.Enqueue(
			Event{
				At:     1,
				Token:  packetToken,
				Record: true,
				Retire: true,
				Result: usb.Result{
					Bytes:   3,
					Status:  usb.IOFailure,
					Cause:   -71,
					Packets: h.packetInput[:],
				},
			},
		),
		usb.OK,
	) ||
		!h.expect(h.Native.Advance(1), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if _, c = h.Pool.Take(
		packetToken,
		h.packetOutput[:1],
	); !h.expect(
		c,
		usb.ShortBuffer,
	) {
		return h.checks, usb.AdapterFault
	}
	packetCompletion, c := h.Pool.Take(packetToken, h.packetOutput[:])
	if !h.expect(c, usb.OK) || packetCompletion.Result.Bytes != 3 ||
		h.packetOutput[1].Cause != -71 ||
		h.packetOutput[0].Bytes != 2 {
		return h.checks, usb.AdapterFault
	}
	h.Stage = "early completion and stalled consumer"
	h.Native.Immediate = true
	t, c := h.Runtime.Submit(h.endpoint, h.buffer[:], 0)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if _, c = h.Runtime.Submit(
		h.endpoint,
		h.other[:],
		0,
	); !h.expect(
		c,
		usb.Exhausted,
	) {
		return h.checks, usb.AdapterFault
	}
	result, c := h.Pool.Take(t, nil)
	if !h.expect(c, usb.OK) || result.Result.Bytes != 16 ||
		result.Endpoint != h.endpoint {
		return h.checks, usb.AdapterFault
	}
	h.Native.Immediate = false
	h.Stage = "cancel race and deferred copyback"
	t, c = h.Runtime.Submit(h.endpoint, h.buffer[:], 0)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if !h.expect(h.Runtime.Cancel(t), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if !h.expect(
		h.Native.Enqueue(
			Event{
				At:     10,
				Token:  t,
				Record: true,
				Result: usb.Result{Bytes: 3, Status: usb.OK},
			},
		),
		usb.OK,
	) {
		return h.checks, usb.AdapterFault
	}
	h.payload = [3]byte{4, 5, 6}
	if !h.expect(
		h.Native.Enqueue(
			Event{At: 12, Token: t, Retire: true, Payload: h.payload[:]},
		),
		usb.OK,
	) {
		return h.checks, usb.AdapterFault
	}
	if !h.expect(h.Native.Advance(10), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if _, c = h.Pool.Peek(t); !h.expect(c, usb.InvalidState) {
		return h.checks, usb.AdapterFault
	}
	if _, c = h.Runtime.Submit(
		h.endpoint,
		h.other[:],
		0,
	); !h.expect(
		c,
		usb.Exhausted,
	) {
		return h.checks, usb.AdapterFault
	}
	if !h.expect(h.Native.Advance(12), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	result, c = h.Pool.Take(t, nil)
	if !h.expect(c, usb.OK) || result.Result.Status != usb.OK ||
		!result.StopRequested ||
		result.Result.Bytes != 3 ||
		h.buffer[2] != 6 {
		return h.checks, usb.AdapterFault
	}
	h.Stage = "detach with old native work"
	oldToken, c := h.Runtime.Submit(h.endpoint, h.buffer[:], 0)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	oldAttachment := h.attachment
	if !h.expect(h.State.Detach(oldAttachment), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	h.attachment, c = h.State.Attach(1, 3, usb.Full)
	if !h.expect(c, usb.OK) || h.attachment == oldAttachment {
		return h.checks, usb.AdapterFault
	}
	h.endpoint, c = h.bind(h.attachment)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if !h.expect(
		h.Native.Enqueue(
			Event{
				At:     13,
				Token:  oldToken,
				Record: true,
				Retire: true,
				Result: usb.Result{
					Bytes:  2,
					Status: usb.Disconnected,
					Cause:  -19,
				},
			},
		),
		usb.OK,
	) ||
		!h.expect(h.Native.Advance(13), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	result, c = h.Pool.Take(oldToken, nil)
	if !h.expect(c, usb.OK) || result.Endpoint.Attachment != oldAttachment ||
		result.Result.Bytes != 2 ||
		result.Result.Cause != -19 {
		return h.checks, usb.AdapterFault
	}
	t, c = h.Runtime.Submit(h.endpoint, h.buffer[:], 0)
	if !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if !h.expect(
		h.Native.Enqueue(
			Event{At: 14, Token: oldToken, Record: true, Result: usb.Result{}},
		),
		usb.OK,
	) ||
		!h.expect(h.Native.Advance(14), usb.Stale) {
		return h.checks, usb.AdapterFault
	}
	h.Stage = "teardown without premature handback"
	h.Pool.StopAccepting()
	if _, c = h.Runtime.Submit(
		h.endpoint,
		h.other[:],
		0,
	); !h.expect(
		c,
		usb.InvalidState,
	) {
		return h.checks, usb.AdapterFault
	}
	if !h.expect(h.Pool.Record(t, usb.Result{Status: usb.Cancelled}), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	if _, c = h.Pool.Take(t, nil); !h.expect(c, usb.InvalidState) {
		return h.checks, usb.AdapterFault
	}
	if !h.expect(
		h.Native.Enqueue(Event{At: 15, Token: t, Retire: true}),
		usb.OK,
	) ||
		!h.expect(h.Native.Advance(15), usb.OK) ||
		!h.expect(h.Pool.Release(t), usb.OK) {
		return h.checks, usb.AdapterFault
	}
	// Reinitialization after quiescent handback preserves stale-token
	// protection.
	if c = h.Pool.Init(
		h.slots[:],
		h.completions[:],
		h.packets[:],
		1,
		32,
	); !h.expect(
		c,
		usb.OK,
	) {
		return h.checks, usb.AdapterFault
	}
	if c = h.State.Detach(other); !h.expect(c, usb.OK) {
		return h.checks, usb.AdapterFault
	}
	h.Stage = "native rejection and contradiction"
	h.Native.Reject = usb.Unsupported
	if _, c = h.Runtime.Submit(
		h.endpoint,
		h.buffer[:],
		0,
	); !h.expect(
		c,
		usb.Unsupported,
	) {
		return h.checks, usb.AdapterFault
	}
	h.Native.Immediate = true
	if _, c = h.Runtime.Submit(
		h.endpoint,
		h.buffer[:],
		0,
	); !h.expect(
		c,
		usb.AdapterFault,
	) {
		return h.checks, usb.AdapterFault
	}
	if _, c = h.Runtime.Submit(
		h.endpoint,
		h.other[:],
		0,
	); !h.expect(
		c,
		usb.AdapterFault,
	) {
		return h.checks, usb.AdapterFault
	}
	if c = h.Pool.Init(
		h.slots[:],
		h.completions[:],
		h.packets[:],
		1,
		32,
	); !h.expect(
		c,
		usb.OK,
	) {
		return h.checks, usb.AdapterFault
	}
	h.Native.Reject = usb.OK
	h.Stage = "steady state"
	return h.checks, usb.OK
}

// Cycle is the steady-state public submit/retire/handback path used for host
// allocation measurements. Setup/report formatting is deliberately excluded.
func (h *Harness) Cycle() usb.Code {
	h.Native.Immediate = true
	t, c := h.Runtime.Submit(h.endpoint, h.buffer[:], 0)
	if c != usb.OK {
		return c
	}
	result, c := h.Pool.Take(t, nil)
	if c != usb.OK {
		return c
	}
	if result.Result.Bytes != len(h.buffer) || result.Endpoint != h.endpoint {
		return usb.AdapterFault
	}
	return usb.OK
}
