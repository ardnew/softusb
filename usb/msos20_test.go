package usb

import "testing"

func TestMSOS20WinUSBAndBOSIntegration(t *testing.T) {
	// Build Compatible ID ("WINUSB") + DeviceInterfaceGUIDs registry property.
	var compat [20]byte
	if c := MSOS20WinUSBCompatibleID().MarshalTo(compat[:]); c != OK {
		t.Fatalf("CompatibleID MarshalTo: %v", c)
	}

	var prop [256]byte
	propLen, c := MarshalMSOS20RegistryProperty(
		prop[:],
		MSOS20RegMultiSZ,
		"DeviceInterfaceGUIDs",
		"{12345678-1234-1234-1234-1234567890ab}",
	)
	if c != OK {
		t.Fatalf("MarshalMSOS20RegistryProperty: %v", c)
	}

	var fnSubset [300]byte
	fnLen, c := MarshalMSOS20FunctionSubset(
		fnSubset[:],
		0,
		compat[:],
		prop[:propLen],
	)
	if c != OK {
		t.Fatalf("MarshalMSOS20FunctionSubset: %v", c)
	}

	var setBuf [320]byte
	setLen, c := MarshalMSOS20DescriptorSet(setBuf[:], 0, fnSubset[:fnLen])
	if c != OK {
		t.Fatalf("MarshalMSOS20DescriptorSet: %v", c)
	}
	if c := ValidateMSOS20DescriptorSet(setBuf[:setLen]); c != OK {
		t.Fatalf("ValidateMSOS20DescriptorSet: %v", c)
	}

	// Build a BOS containing both WebUSB + MS OS 2.0 platform capabilities.
	var webCap [24]byte
	if c := (WebUSBPlatformCapability{VendorCode: 0x21, LandingPage: 1}).MarshalTo(
		webCap[:],
	); c != OK {
		t.Fatalf("WebUSBPlatformCapability: %v", c)
	}
	var msCap [28]byte
	wantMS := MSOS20PlatformCapability{
		WindowsVersion:      MSOS20Windows81,
		DescriptorSetLength: uint16(setLen),
		VendorCode:          0x22,
	}
	if c := wantMS.MarshalTo(msCap[:]); c != OK {
		t.Fatalf("MSOS20PlatformCapability: %v", c)
	}
	gotMS, c := DecodeMSOS20PlatformCapability(msCap[:])
	if c != OK || gotMS != wantMS {
		t.Fatalf(
			"DecodeMSOS20PlatformCapability = (%+v, %v), want (%+v, OK)",
			gotMS,
			c,
			wantMS,
		)
	}

	var bos [64]byte
	bosLen, c := MarshalBOS(bos[:], webCap[:], msCap[:])
	if c != OK || bosLen != 5+24+28 {
		t.Fatalf("MarshalBOS = (%d, %v), want (57, OK)", bosLen, c)
	}
	if c := ValidateBOS(bos[:bosLen]); c != OK {
		t.Fatalf("ValidateBOS: %v", c)
	}
}

func TestMSOS20ValidationRejectsMalformed(t *testing.T) {
	if c := ValidateMSOS20DescriptorSet([]byte{1, 2, 3}); c != ShortBuffer {
		t.Fatalf("short set = %v, want ShortBuffer", c)
	}
	var compat [20]byte
	_ = MSOS20WinUSBCompatibleID().MarshalTo(compat[:])
	var setBuf [64]byte
	n, c := MarshalMSOS20DescriptorSet(setBuf[:], 0, compat[:])
	if c != OK {
		t.Fatalf("MarshalMSOS20DescriptorSet: %v", c)
	}
	// Wrong wTotalLength.
	bad := append([]byte(nil), setBuf[:n]...)
	bad[8] ^= 0x01
	if c := ValidateMSOS20DescriptorSet(bad); c != Malformed {
		t.Fatalf("bad total length = %v, want Malformed", c)
	}
	// Wrong UUID in platform capability.
	var msCap [28]byte
	_ = (MSOS20PlatformCapability{DescriptorSetLength: uint16(n), VendorCode: 1}).MarshalTo(
		msCap[:],
	)
	msCap[10] ^= 0xff
	if _, c := DecodeMSOS20PlatformCapability(msCap[:]); c != Malformed {
		t.Fatalf("bad UUID = %v, want Malformed", c)
	}
}
