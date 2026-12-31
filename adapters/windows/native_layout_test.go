//go:build windows && (amd64 || arm64)

package windows

import (
	"testing"
	"unsafe"
)

func TestNativeLayouts(t *testing.T) {
	if unsafe.Sizeof(GUID{}) != 16 {
		t.Fatalf("GUID size=%d", unsafe.Sizeof(GUID{}))
	}
	if unsafe.Sizeof(winUSBInterfaceDescriptor{}) != 9 {
		t.Fatalf(
			"USB_INTERFACE_DESCRIPTOR size=%d",
			unsafe.Sizeof(winUSBInterfaceDescriptor{}),
		)
	}
	if unsafe.Sizeof(spDeviceInterfaceData{}) != 32 ||
		unsafe.Offsetof(spDeviceInterfaceData{}.Reserved) != 24 {
		t.Fatalf(
			"SP_DEVICE_INTERFACE_DATA size=%d reserved=%d",
			unsafe.Sizeof(spDeviceInterfaceData{}),
			unsafe.Offsetof(spDeviceInterfaceData{}.Reserved),
		)
	}
	if unsafe.Sizeof(spDevInfoData{}) != 32 ||
		unsafe.Offsetof(spDevInfoData{}.Reserved) != 24 {
		t.Fatalf(
			"SP_DEVINFO_DATA size=%d reserved=%d",
			unsafe.Sizeof(spDevInfoData{}),
			unsafe.Offsetof(spDevInfoData{}.Reserved),
		)
	}
	if unsafe.Sizeof(winOverlapped{}) != 32 ||
		unsafe.Offsetof(winOverlapped{}.Event) != 24 {
		t.Fatalf(
			"OVERLAPPED size=%d event=%d",
			unsafe.Sizeof(winOverlapped{}),
			unsafe.Offsetof(winOverlapped{}.Event),
		)
	}
	if unsafe.Sizeof(winUSBPipeInfo{}) != 12 ||
		unsafe.Offsetof(winUSBPipeInfo{}.MaximumPacketSize) != 6 ||
		unsafe.Offsetof(winUSBPipeInfo{}.Interval) != 8 {
		t.Fatalf(
			"WINUSB_PIPE_INFORMATION layout size=%d max=%d interval=%d",
			unsafe.Sizeof(winUSBPipeInfo{}),
			unsafe.Offsetof(winUSBPipeInfo{}.MaximumPacketSize),
			unsafe.Offsetof(winUSBPipeInfo{}.Interval),
		)
	}
	if unsafe.Sizeof(winUSBPipeInfoEx{}) != 16 ||
		unsafe.Offsetof(winUSBPipeInfoEx{}.MaximumBytesPerInterval) != 12 {
		t.Fatalf(
			"WINUSB_PIPE_INFORMATION_EX size=%d max-interval=%d",
			unsafe.Sizeof(winUSBPipeInfoEx{}),
			unsafe.Offsetof(winUSBPipeInfoEx{}.MaximumBytesPerInterval),
		)
	}
	if unsafe.Sizeof(usbdIsoPacketDescriptor{}) != 12 ||
		unsafe.Offsetof(usbdIsoPacketDescriptor{}.Status) != 8 {
		t.Fatalf(
			"USBD_ISO_PACKET_DESCRIPTOR size=%d status=%d",
			unsafe.Sizeof(usbdIsoPacketDescriptor{}),
			unsafe.Offsetof(usbdIsoPacketDescriptor{}.Status),
		)
	}
}
