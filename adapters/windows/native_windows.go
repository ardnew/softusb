//go:build windows && (amd64 || arm64)

package windows

import (
	"encoding/binary"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	invalidHandleValue          uintptr = ^uintptr(0)
	fileShareRead                       = 1
	fileShareWrite                      = 2
	openExisting                        = 3
	genericRead                         = 0x80000000
	genericWrite                        = 0x40000000
	fileFlagOverlapped                  = 0x40000000
	memCommit                           = 0x1000
	memReserve                          = 0x2000
	memRelease                          = 0x8000
	pageReadWrite                       = 4
	waitObject0                         = 0
	waitTimeout                         = 258
	maximumWaitObjects                  = 64
	ioctlUSBGetNodeInfo                 = 0x00220408
	ioctlUSBGetNodeConnection           = 0x00220448
	ioctlUSBGetNodeConnectionV2         = 0x0022045c
	ioctlUSBGetDescriptor               = 0x00220410
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	setupapi = syscall.NewLazyDLL("setupapi.dll")
	cfgmgr32 = syscall.NewLazyDLL("cfgmgr32.dll")
	winusb   = syscall.NewLazyDLL("winusb.dll")

	pCreateFileW            = kernel32.NewProc("CreateFileW")
	pCreateEventW           = kernel32.NewProc("CreateEventW")
	pCloseHandle            = kernel32.NewProc("CloseHandle")
	pVirtualAlloc           = kernel32.NewProc("VirtualAlloc")
	pVirtualFree            = kernel32.NewProc("VirtualFree")
	pResetEvent             = kernel32.NewProc("ResetEvent")
	pWaitForMultipleObjects = kernel32.NewProc("WaitForMultipleObjects")
	pCancelIoEx             = kernel32.NewProc("CancelIoEx")
	pDeviceIoControl        = kernel32.NewProc("DeviceIoControl")
	pSetupDiGetClassDevsW   = setupapi.NewProc("SetupDiGetClassDevsW")
	pSetupDiEnumDeviceIf    = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	pSetupDiGetIfDetailW    = setupapi.NewProc(
		"SetupDiGetDeviceInterfaceDetailW",
	)
	pSetupDiDestroyList       = setupapi.NewProc("SetupDiDestroyDeviceInfoList")
	pCMGetParent              = cfgmgr32.NewProc("CM_Get_Parent")
	pCMGetDeviceIDSize        = cfgmgr32.NewProc("CM_Get_Device_ID_Size")
	pCMGetDeviceIDW           = cfgmgr32.NewProc("CM_Get_Device_IDW")
	pCMGetDeviceInterfaceSize = cfgmgr32.NewProc(
		"CM_Get_Device_Interface_List_SizeW",
	)
	pCMGetDeviceInterfaceList = cfgmgr32.NewProc(
		"CM_Get_Device_Interface_ListW",
	)
	pCMGetDevNodePropertyW = cfgmgr32.NewProc("CM_Get_DevNode_PropertyW")

	pWinUsbInitialize     = winusb.NewProc("WinUsb_Initialize")
	pWinUsbGetAssociated  = winusb.NewProc("WinUsb_GetAssociatedInterface")
	pWinUsbQueryInterface = winusb.NewProc("WinUsb_QueryInterfaceSettings")
	pWinUsbGetAlternate   = winusb.NewProc(
		"WinUsb_GetCurrentAlternateSetting",
	)
	pWinUsbSetAlternate = winusb.NewProc(
		"WinUsb_SetCurrentAlternateSetting",
	)
	pWinUsbQueryPipe        = winusb.NewProc("WinUsb_QueryPipe")
	pWinUsbQueryPipeEx      = winusb.NewProc("WinUsb_QueryPipeEx")
	pWinUsbReadPipe         = winusb.NewProc("WinUsb_ReadPipe")
	pWinUsbWritePipe        = winusb.NewProc("WinUsb_WritePipe")
	pWinUsbControlTransfer  = winusb.NewProc("WinUsb_ControlTransfer")
	pWinUsbOverlappedResult = winusb.NewProc("WinUsb_GetOverlappedResult")
	pWinUsbAbortPipe        = winusb.NewProc("WinUsb_AbortPipe")
	pWinUsbResetPipe        = winusb.NewProc("WinUsb_ResetPipe")
	pWinUsbFree             = winusb.NewProc("WinUsb_Free")
	pWinUsbGetPowerPolicy   = winusb.NewProc("WinUsb_GetPowerPolicy")
	pWinUsbSetPowerPolicy   = winusb.NewProc("WinUsb_SetPowerPolicy")
	pWinUsbRegisterIsoch    = winusb.NewProc("WinUsb_RegisterIsochBuffer")
	pWinUsbUnregisterIsoch  = winusb.NewProc("WinUsb_UnregisterIsochBuffer")
	pWinUsbReadIsochAsap    = winusb.NewProc("WinUsb_ReadIsochPipeAsap")
)

func lastWinError(err error) uint32 {
	if err == nil {
		return 0
	}
	if code, ok := err.(syscall.Errno); ok {
		return uint32(code)
	}
	return 0
}

//go:uintptrescapes
func callBool(proc *syscall.LazyProc, args ...uintptr) (bool, uint32) {
	r, _, e := proc.Call(args...)
	return r != 0, lastWinError(e)
}

//go:uintptrescapes
func callValue(proc *syscall.LazyProc, args ...uintptr) (uintptr, uint32) {
	r, _, e := proc.Call(args...)
	return r, lastWinError(e)
}

func winError(operation, layer string, code uint32) error {
	return &Error{Operation: operation, Layer: layer, Code: code}
}

func utf16Pointer(
	s string,
) (*uint16, error) {
	return syscall.UTF16PtrFromString(s)
}

func createFile(path string, access, share, flags uint32) (uintptr, uint32) {
	w, err := utf16Pointer(path)
	if err != nil {
		return invalidHandleValue, errorInvalidName
	}
	h, code := callValue(
		pCreateFileW,
		uintptr(unsafe.Pointer(w)),
		uintptr(access),
		uintptr(share),
		0,
		openExisting,
		uintptr(flags),
		0,
	)
	runtime.KeepAlive(w)
	if h == invalidHandleValue {
		return h, code
	}
	return h, 0
}

func createEvent() (uintptr, uint32) {
	// Manual-reset events are shared only by one request's distinct
	// OVERLAPPEDs.
	h, code := callValue(pCreateEventW, 0, 1, 0, 0)
	if h == 0 {
		return 0, code
	}
	return h, 0
}

func closeHandle(h uintptr) uint32 {
	if h == 0 || h == invalidHandleValue {
		return 0
	}
	ok, code := callBool(pCloseHandle, h)
	if !ok {
		return code
	}
	return 0
}

func virtualAlloc(size uintptr) (unsafe.Pointer, uint32) {
	p, code := callValue(
		pVirtualAlloc,
		0,
		size,
		memReserve|memCommit,
		pageReadWrite,
	)
	if p == 0 {
		return nil, code
	}
	// Decode VirtualAlloc's native address once; it never names Go heap memory.
	return *(*unsafe.Pointer)(unsafe.Pointer(&p)), 0
}

func virtualFree(p unsafe.Pointer) uint32 {
	if p == nil {
		return 0
	}
	ok, code := callBool(pVirtualFree, uintptr(p), 0, memRelease)
	if !ok {
		return code
	}
	return 0
}

func resetEvent(h uintptr) uint32 {
	ok, code := callBool(pResetEvent, h)
	if !ok {
		return code
	}
	return 0
}

func cancelIo(handle uintptr, overlapped *winOverlapped) uint32 {
	ok, code := callBool(
		pCancelIoEx,
		handle,
		uintptr(unsafe.Pointer(overlapped)),
	)
	if !ok {
		return code
	}
	return 0
}

// deviceIoControl uses a caller-owned byte-count cell and caller-owned buffers.
func deviceIoControl(
	handle uintptr,
	code uint32,
	in, out unsafe.Pointer,
	inBytes, outBytes uint32,
	returned *uint32,
) uint32 {
	*returned = 0
	ok, last := callBool(
		pDeviceIoControl,
		handle,
		uintptr(code),
		uintptr(in),
		uintptr(inBytes),
		uintptr(out),
		uintptr(outBytes),
		uintptr(unsafe.Pointer(returned)),
		0,
	)
	runtime.KeepAlive(in)
	runtime.KeepAlive(out)
	runtime.KeepAlive(returned)
	if !ok {
		return last
	}
	return 0
}

func waitHandles(handles []uintptr, timeout uint32) (int, uint32) {
	if len(handles) == 0 || len(handles) > maximumWaitObjects {
		return -1, errorInvalidParameter
	}
	r, code := callValue(
		pWaitForMultipleObjects,
		uintptr(len(handles)),
		uintptr(unsafe.Pointer(&handles[0])),
		0,
		uintptr(timeout),
	)
	runtime.KeepAlive(handles)
	if r == waitTimeout {
		return -1, waitTimeout
	}
	if r == invalidHandleValue {
		if code == 0 {
			code = errorInvalidData
		}
		return -1, code
	}
	if r >= waitObject0 && r < waitObject0+uintptr(len(handles)) {
		return int(r - waitObject0), 0
	}
	return -1, errorInvalidData
}

func initializeWinUSB(file uintptr) (uintptr, uint32) {
	var iface uintptr
	ok, code := callBool(
		pWinUsbInitialize,
		file,
		uintptr(unsafe.Pointer(&iface)),
	)
	runtime.KeepAlive(&iface)
	if !ok {
		return 0, code
	}
	return iface, 0
}

func getAssociatedInterface(iface uintptr, index byte) (uintptr, uint32) {
	var associated uintptr
	ok, code := callBool(
		pWinUsbGetAssociated,
		iface,
		uintptr(index),
		uintptr(unsafe.Pointer(&associated)),
	)
	runtime.KeepAlive(&associated)
	if !ok {
		return 0, code
	}
	return associated, 0
}

func queryInterfaceSettings(
	iface uintptr,
	alternate byte,
) (winUSBInterfaceDescriptor, uint32) {
	var desc winUSBInterfaceDescriptor
	ok, code := callBool(
		pWinUsbQueryInterface,
		iface,
		uintptr(alternate),
		uintptr(unsafe.Pointer(&desc)),
	)
	runtime.KeepAlive(&desc)
	if !ok {
		return desc, code
	}
	return desc, 0
}

func getCurrentAlternate(iface uintptr) (byte, uint32) {
	var alternate byte
	ok, code := callBool(
		pWinUsbGetAlternate,
		iface,
		uintptr(unsafe.Pointer(&alternate)),
	)
	runtime.KeepAlive(&alternate)
	if !ok {
		return 0, code
	}
	return alternate, 0
}

func setCurrentAlternate(iface uintptr, alternate byte) uint32 {
	ok, code := callBool(pWinUsbSetAlternate, iface, uintptr(alternate))
	if !ok {
		return code
	}
	return 0
}

func queryPipe(iface uintptr, alternate, index byte) (winUSBPipeInfo, uint32) {
	var info winUSBPipeInfo
	ok, code := callBool(
		pWinUsbQueryPipe,
		iface,
		uintptr(alternate),
		uintptr(index),
		uintptr(unsafe.Pointer(&info)),
	)
	runtime.KeepAlive(&info)
	if !ok {
		return info, code
	}
	return info, 0
}

func queryPipeEx(
	iface uintptr,
	alternate, index byte,
) (winUSBPipeInfoEx, uint32) {
	var info winUSBPipeInfoEx
	ok, code := callBool(
		pWinUsbQueryPipeEx,
		iface,
		uintptr(alternate),
		uintptr(index),
		uintptr(unsafe.Pointer(&info)),
	)
	runtime.KeepAlive(&info)
	if !ok {
		return info, code
	}
	return info, 0
}

func readPipe(
	iface uintptr,
	pipe byte,
	buffer uintptr,
	length uint32,
	overlapped *winOverlapped,
) (bool, uint32) {
	return callBool(
		pWinUsbReadPipe,
		iface,
		uintptr(pipe),
		buffer,
		uintptr(length),
		0,
		uintptr(unsafe.Pointer(overlapped)),
	)
}

func writePipe(
	iface uintptr,
	pipe byte,
	buffer uintptr,
	length uint32,
	overlapped *winOverlapped,
) (bool, uint32) {
	return callBool(
		pWinUsbWritePipe,
		iface,
		uintptr(pipe),
		buffer,
		uintptr(length),
		0,
		uintptr(unsafe.Pointer(overlapped)),
	)
}

func controlTransfer(
	iface uintptr,
	setup [8]byte,
	buffer uintptr,
	length uint32,
	overlapped *winOverlapped,
) (bool, uint32) {
	// WINUSB_SETUP_PACKET is an eight-byte by-value aggregate in the Windows
	// ABI.
	return callBool(
		pWinUsbControlTransfer,
		iface,
		uintptr(binary.LittleEndian.Uint64(setup[:])),
		buffer,
		uintptr(length),
		0,
		uintptr(unsafe.Pointer(overlapped)),
	)
}

func getOverlappedResult(
	iface uintptr,
	overlapped *winOverlapped,
	transferred *uint32,
) (bool, uint32) {
	*transferred = 0
	ok, code := callBool(
		pWinUsbOverlappedResult,
		iface,
		uintptr(unsafe.Pointer(overlapped)),
		uintptr(unsafe.Pointer(transferred)),
		0,
	)
	return ok, code
}

func getPowerPolicy(
	iface uintptr,
	policy uint32,
	valueLength *uint32,
	value unsafe.Pointer,
) (bool, uint32) {
	ok, code := callBool(
		pWinUsbGetPowerPolicy,
		iface,
		uintptr(policy),
		uintptr(unsafe.Pointer(valueLength)),
		uintptr(value),
	)
	runtime.KeepAlive(valueLength)
	runtime.KeepAlive(value)
	return ok, code
}

func setPowerPolicy(
	iface uintptr,
	policy, valueLength uint32,
	value unsafe.Pointer,
) (bool, uint32) {
	ok, code := callBool(
		pWinUsbSetPowerPolicy,
		iface,
		uintptr(policy),
		uintptr(valueLength),
		uintptr(value),
	)
	runtime.KeepAlive(value)
	return ok, code
}

func abortPipe(iface uintptr, pipe byte) uint32 {
	ok, code := callBool(pWinUsbAbortPipe, iface, uintptr(pipe))
	if !ok {
		return code
	}
	return 0
}

func freeWinUSB(iface uintptr) uint32 {
	if iface == 0 {
		return 0
	}
	ok, code := callBool(pWinUsbFree, iface)
	if !ok {
		return code
	}
	return 0
}

func registerIsoch(
	iface uintptr,
	pipe byte,
	buffer uintptr,
	length uint32,
) (uintptr, uint32) {
	var registration uintptr
	ok, code := callBool(
		pWinUsbRegisterIsoch,
		iface,
		uintptr(pipe),
		buffer,
		uintptr(length),
		uintptr(unsafe.Pointer(&registration)),
	)
	runtime.KeepAlive(&registration)
	if !ok {
		return 0, code
	}
	return registration, 0
}

func unregisterIsoch(registration uintptr) uint32 {
	if registration == 0 {
		return 0
	}
	ok, code := callBool(pWinUsbUnregisterIsoch, registration)
	if !ok {
		return code
	}
	return 0
}

func isochAvailable() bool {
	return pWinUsbRegisterIsoch.Find() == nil &&
		pWinUsbUnregisterIsoch.Find() == nil &&
		pWinUsbReadIsochAsap.Find() == nil
}

func readIsochAsap(
	registration uintptr,
	offset, length uint32,
	continueStream bool,
	packets uint32,
	descriptor *usbdIsoPacketDescriptor,
	overlapped *winOverlapped,
) (bool, uint32) {
	var continuation uintptr
	if continueStream {
		continuation = 1
	}
	return callBool(
		pWinUsbReadIsochAsap,
		registration,
		uintptr(offset),
		uintptr(length),
		continuation,
		uintptr(packets),
		uintptr(unsafe.Pointer(descriptor)),
		uintptr(unsafe.Pointer(overlapped)),
	)
}

const (
	errorInvalidName      = 123
	errorInvalidParameter = 87
	errorInvalidData      = 13
	policyAutoSuspend     = 0x81
	policySuspendDelay    = 0x83
)
