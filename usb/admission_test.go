package usb

import "testing"

func admissionImage() []byte {
	return []byte{
		9,
		2,
		41,
		0,
		1,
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
		2,
		64,
		0,
		0,
	}
}

func admissionCaps() Capabilities {
	return Capabilities{
		Mode:              ManagedFunction,
		Speeds:            1 << Full,
		Transfers:         1 << Bulk,
		Configurations:    AnyConfiguration,
		AlternateSettings: true,
		MaxInterfaces:     1,
		MaxIN:             1,
		MaxOUT:            0,
		MaxEndpointNumber: 7,
		Control:           DelayNoDataStatus,
		Cancel:            CancelPipe,
	}
}

func TestWireValidButNativeUnsupported(t *testing.T) {
	image := admissionImage()
	need := Admission{Mode: ManagedFunction, Speed: Full}
	caps := admissionCaps()
	if c := AdmitConfig(image, caps, need); c != OK {
		t.Fatal(c)
	}
	// Two IN descriptors in exclusive alternates require one physical IN slot.
	caps.AlternateSettings = false
	if c := AdmitConfig(image, caps, need); c != Unsupported {
		t.Fatal(c)
	}
	caps = admissionCaps()
	need.Control = RejectOUTBeforeStatus
	if c := AdmitConfig(image, caps, need); c != Unsupported {
		t.Fatal(c)
	}
	need.Control = 0
	need.Isolation = CancelRequest
	if c := AdmitConfig(image, caps, need); c != Unsupported {
		t.Fatal(c)
	}
	need.Isolation = CancelPipe
	caps.Configurations = FirstConfiguration
	need.Index = 1
	if c := AdmitConfig(image, caps, need); c != Unsupported {
		t.Fatal(c)
	}
	need.Index = 0
	if c := AdmitConfig(image, caps, need); c != OK {
		t.Fatal(c)
	}
	caps.Configurations = ObservedConfiguration
	need.ObservedValue = 1
	if c := AdmitConfig(image, caps, need); c != InvalidState {
		t.Fatal(c)
	}
	need.ObservedValue = 7
	if c := AdmitConfig(image, caps, need); c != OK {
		t.Fatal(c)
	}
}

func TestImageResolvesIndexesAndLocalizedReferences(t *testing.T) {
	var device [18]byte
	d := DeviceDescriptor{
		USB:               0x0200,
		MaxPacketSize0:    64,
		NumConfigurations: 2,
		Product:           1,
	}
	if c := d.MarshalTo(device[:]); c != OK {
		t.Fatal(c)
	}
	first, second := admissionImage(), admissionImage()
	second[5] = 9
	languages := []byte{6, 3, 9, 4, 17, 4}
	english := []byte{4, 3, 'A', 0}
	japanese := []byte{6, 3, 0x3d, 0xd8, 0x80, 0xde}
	image := Image{
		Speed:          Full,
		Device:         device[:],
		Configurations: [][]byte{first, second},
		Languages:      languages,
		Strings: []LocalizedString{
			{1, 0x0409, english},
			{1, 0x0411, japanese},
		},
	}
	if c := image.Validate(); c != OK {
		t.Fatal(c)
	}
	view, c := image.Configuration(1, false)
	if c != OK || view.Value() != 9 {
		t.Fatalf("%v %v", view.Value(), c)
	}
	if _, c = image.Configuration(9, false); c != Unsupported {
		t.Fatal(c)
	}
	image.Strings = image.Strings[:1]
	if c = image.Validate(); c != Malformed {
		t.Fatal(c)
	}
	image.Strings = append(image.Strings, LocalizedString{1, 0x0411, japanese})
	second[5] = 7
	if c = image.Validate(); c != Malformed {
		t.Fatal(c)
	}
}

func TestAdmissionNeverPanicsOnEmptyView(t *testing.T) {
	if c := AdmitView(
		ConfigView{},
		admissionCaps(),
		Admission{Mode: ManagedFunction, Speed: Full},
	); c != InvalidState {
		t.Fatal(c)
	}
}
