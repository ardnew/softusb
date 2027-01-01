package usb

import "testing"

func TestWebUSBBOSRoundTripAndValidation(t *testing.T) {
	var capBuf [24]byte
	wantCap := WebUSBPlatformCapability{
		Version:     WebUSBVersion,
		VendorCode:  0x21,
		LandingPage: 1,
	}
	if c := wantCap.MarshalTo(capBuf[:]); c != OK {
		t.Fatalf("MarshalTo: %v", c)
	}
	gotCap, c := DecodeWebUSBPlatformCapability(capBuf[:])
	if c != OK || gotCap != wantCap {
		t.Fatalf(
			"DecodeWebUSBPlatformCapability = (%+v, %v), want (%+v, OK)",
			gotCap,
			c,
			wantCap,
		)
	}

	var bosBuf [29]byte
	n, c := MarshalBOS(bosBuf[:], capBuf[:])
	if c != OK || n != 29 {
		t.Fatalf("MarshalBOS = (%d, %v), want (29, OK)", n, c)
	}
	if c := ValidateBOS(bosBuf[:n]); c != OK {
		t.Fatalf("ValidateBOS: %v", c)
	}
	hdr, c := DecodeBOSDescriptor(bosBuf[:5])
	if c != OK || hdr.TotalLength != 29 || hdr.NumDeviceCaps != 1 {
		t.Fatalf("DecodeBOSDescriptor = (%+v, %v)", hdr, c)
	}

	// Corrupted capability count fails validation.
	bad := append([]byte(nil), bosBuf[:n]...)
	bad[4] = 2
	if c := ValidateBOS(bad); c != Malformed {
		t.Fatalf("ValidateBOS wrong cap count = %v, want Malformed", c)
	}

	// Corrupted UUID fails WebUSB decode.
	badCap := capBuf
	badCap[4] ^= 0xff
	if _, c := DecodeWebUSBPlatformCapability(badCap[:]); c != Malformed {
		t.Fatalf(
			"DecodeWebUSBPlatformCapability bad UUID = %v, want Malformed",
			c,
		)
	}
}

func TestWebUSBURLRoundTrip(t *testing.T) {
	var buf [64]byte
	n, c := EncodeWebUSBURL(buf[:], WebUSBSchemeHTTPS, "example.com/softusb")
	if c != OK || n != 3+len("example.com/softusb") {
		t.Fatalf("EncodeWebUSBURL = (%d, %v)", n, c)
	}
	scheme, url, c := DecodeWebUSBURL(buf[:n])
	if c != OK || scheme != WebUSBSchemeHTTPS || url != "example.com/softusb" {
		t.Fatalf("DecodeWebUSBURL = (%d, %q, %v)", scheme, url, c)
	}
	if _, c := EncodeWebUSBURL(
		buf[:5],
		WebUSBSchemeHTTPS,
		"example.com/softusb",
	); c != ShortBuffer {
		t.Fatalf("EncodeWebUSBURL short buffer = %v, want ShortBuffer", c)
	}
	if _, c := EncodeWebUSBURL(buf[:], 99, "example.com"); c != Malformed {
		t.Fatalf("EncodeWebUSBURL bad scheme = %v, want Malformed", c)
	}
}

func TestImageValidateBOSRequiresUSB201(t *testing.T) {
	var capBuf [24]byte
	if c := (WebUSBPlatformCapability{VendorCode: 1}).MarshalTo(
		capBuf[:],
	); c != OK {
		t.Fatalf("MarshalTo: %v", c)
	}
	var bosBuf [29]byte
	n, c := MarshalBOS(bosBuf[:], capBuf[:])
	if c != OK {
		t.Fatalf("MarshalBOS: %v", c)
	}
	cfg := []byte{
		9, DescriptorConfiguration, 18, 0, 1, 1, 0, 0x80, 50,
		9, DescriptorInterface, 0, 0, 0, 0xff, 0, 0, 0,
	}
	dev := []byte{
		18, DescriptorDevice, 0x00, 0x02, 0xff, 0, 0, 64,
		0x09, 0x12, 0x01, 0x00, 0x00, 0x01, 0, 0, 0, 1,
	}

	img := Image{
		Speed:          Full,
		Device:         dev,
		Configurations: [][]byte{cfg},
		BOS:            bosBuf[:n],
	}
	if c := img.Validate(); c != Malformed {
		t.Fatalf(
			"Image.Validate with bcdUSB=0x0200 and BOS = %v, want Malformed",
			c,
		)
	}

	dev201 := append([]byte(nil), dev...)
	dev201[2], dev201[3] = 0x01, 0x02 // bcdUSB 2.01
	img.Device = dev201
	if c := img.Validate(); c != OK {
		t.Fatalf("Image.Validate with bcdUSB=0x0201 and BOS = %v, want OK", c)
	}
}
