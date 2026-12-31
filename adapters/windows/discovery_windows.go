//go:build windows && (amd64 || arm64)

package windows

import (
	"encoding/binary"
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"github.com/ardnew/softusb/usb"
)

const (
	digcfPresent          = 0x00000002
	digcfDeviceInterface  = 0x00000010
	cmGetInterfacePresent = 0
	crSuccess             = 0
	crNoSuchDevNode       = 0x0000000d
	devpropTypeUint32     = 7
	connectionConnected   = 1
	connectionLowSpeed    = 0
	connectionFullSpeed   = 1
	connectionHighSpeed   = 2
)

var (
	usbHubInterfaceGUID = GUID{
		Data1: 0xf18a0e88,
		Data2: 0xc30c,
		Data3: 0x11d0,
		Data4: [8]byte{0x88, 0x15, 0x00, 0x0a, 0xc9, 0x06, 0xbe, 0xd8},
	}
	deviceAddressKey = devPropKey{
		Format: GUID{
			Data1: 0xa45c254e,
			Data2: 0xdf1c,
			Data3: 0x4efd,
			Data4: [8]byte{0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0},
		},
		PID: 30,
	}
)

type interfacePath struct {
	path string
	dev  spDevInfoData
}

type hubConnection struct {
	path       string
	parent     uint32
	port       uint32
	rootBusID  string
	address    uint8
	speed      usb.Speed
	configured uint8
	device     usb.DeviceDescriptor
}

// Discover returns only present interfaces that still map to a connected USB
// device. The exact interface class [GUID] is supplied by the device function.
func Discover(class GUID) ([]DeviceInfo, error) {
	if !validGUID(class) {
		return nil, usb.Malformed
	}
	paths, err := enumerateInterfacePaths(class)
	if err != nil {
		return nil, err
	}
	devices := make([]DeviceInfo, 0, len(paths))
	for _, item := range paths {
		info, err := inspectInterface(class, item)
		if err != nil {
			if isGone(err) {
				continue
			}
			return devices, err
		}
		devices = append(devices, info)
	}
	return devices, nil
}

// HubDevice is a read-only USB hub topology observation. It cannot be passed to
// [Host.Open]; use [Discover] with a WinUSB interface class [GUID] to open a device.
type HubDevice struct {
	BusID          string
	PortPath       []uint8
	Address        uint8
	VendorID       uint16
	ProductID      uint16
	DeviceClass    uint8
	Device         usb.DeviceDescriptor
	Manufacturer   string
	Product        string
	Serial         string
	Speed          usb.Speed
	NativeSpeed    uint8
	SuperSpeed     bool
	SuperSpeedPlus bool
	Configuration  uint8
	IsHub          bool
	IsRootHub      bool
	RawConfigs     [][]byte
}

// DiscoverHubDevices enumerates all present USB hubs and their connected ports
// read-only, without opening devices or claiming drivers.
func DiscoverHubDevices() ([]HubDevice, error) {
	return discoverHubDevices(false)
}

// DiscoverHubDevicesWithDescriptors enumerates all present USB hubs and their
// connected ports read-only and also fetches cached configuration descriptors.
func DiscoverHubDevicesWithDescriptors() ([]HubDevice, error) {
	return discoverHubDevices(true)
}

func discoverHubDevices(withDescriptors bool) ([]HubDevice, error) {
	hubs, err := enumerateInterfacePaths(usbHubInterfaceGUID)
	if err != nil {
		return nil, err
	}
	devices := make([]HubDevice, 0, len(hubs)*2)
	for _, hub := range hubs {
		found, err := inspectHub(hub, withDescriptors)
		if err != nil {
			if isGone(err) {
				continue
			}
			return devices, err
		}
		devices = append(devices, found...)
	}
	return devices, nil
}

func inspectHub(hub interfacePath, withDescriptors bool) ([]HubDevice, error) {
	rootID, hubPorts, err := hubTopology(hub.dev.DevInst)
	if err != nil {
		return nil, err
	}
	handle, code := createFile(hub.path, 0, fileShareRead|fileShareWrite, 0)
	if handle == invalidHandleValue {
		return nil, winError("CreateFileW(USB hub)", "Win32", code)
	}
	defer closeHandle(handle)
	numPorts, err := readHubPortCount(handle)
	if err != nil {
		return nil, err
	}
	out := make([]HubDevice, 0, int(numPorts)+1)
	if len(hubPorts) == 0 {
		out = append(out, HubDevice{
			BusID:       rootID,
			DeviceClass: 0x09,
			IsHub:       true,
			IsRootHub:   true,
		})
	}
	for port := uint32(1); port <= uint32(numPorts); port++ {
		conn, err := readHubConnectionHandle(handle, port)
		if err != nil {
			if isGone(err) {
				continue
			}
			return out, err
		}
		if conn.ConnectionStatus != connectionConnected {
			continue
		}
		path := make([]uint8, len(hubPorts)+1)
		copy(path, hubPorts)
		path[len(hubPorts)] = uint8(port)
		speed, _ := usbSpeed(conn.Speed)
		ss, ssp := readHubConnectionV2Handle(handle, port)
		if conn.Speed == 3 {
			ss = true
		}
		var configs [][]byte
		var mfg, prod, serial string
		if withDescriptors {
			for idx := uint8(0); idx < conn.DeviceDescriptor.NumConfigurations; idx++ {
				raw, err := readHubDescriptorHandle(handle, port, usb.DescriptorConfiguration, idx, 0, 0xffff)
				if err != nil {
					break
				}
				if cfg, c := usb.DecodeConfigDescriptor(raw); c == usb.OK && int(cfg.TotalLength) <= len(raw) {
					raw = raw[:cfg.TotalLength]
				}
				configs = append(configs, raw)
			}
			mfg, prod, serial = readHubDeviceStrings(handle, port, conn.DeviceDescriptor)
		}
		out = append(out, HubDevice{
			BusID:          rootID,
			PortPath:       path,
			Address:        uint8(conn.DeviceAddress),
			VendorID:       conn.DeviceDescriptor.VendorID,
			ProductID:      conn.DeviceDescriptor.ProductID,
			DeviceClass:    conn.DeviceDescriptor.Class,
			Device:         conn.DeviceDescriptor,
			Manufacturer:   mfg,
			Product:        prod,
			Serial:         serial,
			Speed:          speed,
			NativeSpeed:    conn.Speed,
			SuperSpeed:     ss,
			SuperSpeedPlus: ssp,
			Configuration:  conn.CurrentConfigurationValue,
			IsHub:          conn.DeviceIsHub != 0,
			RawConfigs:     configs,
		})
	}
	return out, nil
}

func hubTopology(devInst uint32) (string, []uint8, error) {
	current := devInst
	var rev []uint8
	for depth := 0; depth < 32; depth++ {
		parent, code := parentOf(current)
		if code == crNoSuchDevNode {
			break
		}
		if code != crSuccess {
			return "", nil, winError("CM_Get_Parent(hub)", "CfgMgr32", code)
		}
		_, isHub, err := hubPathForDevNode(parent)
		if err != nil {
			return "", nil, err
		}
		if !isHub {
			break
		}
		port, err := deviceAddress(current)
		if err != nil {
			return "", nil, err
		}
		rev = append(rev, uint8(port))
		current = parent
	}
	rootID, err := deviceID(current)
	if err != nil {
		return "", nil, err
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rootID, rev, nil
}

func readHubPortCount(handle uintptr) (uint8, error) {
	var info [hubNodeInfoBytes]byte
	var returned uint32
	code := deviceIoControl(
		handle,
		ioctlUSBGetNodeInfo,
		unsafe.Pointer(&info[0]),
		unsafe.Pointer(&info[0]),
		uint32(len(info)),
		uint32(len(info)),
		&returned,
	)
	if code != 0 {
		return 0, winError("IOCTL_USB_GET_NODE_INFORMATION", "Win32", code)
	}
	if returned > uint32(len(info)) {
		return 0, usb.AdapterFault
	}
	ports, c := decodeHubInfo(info[:returned])
	if c != usb.OK {
		return 0, c
	}
	return ports, nil
}

func enumerateInterfacePaths(class GUID) (_ []interfacePath, err error) {
	paths := make([]interfacePath, 0)
	set, code := callValue(
		pSetupDiGetClassDevsW,
		uintptr(unsafe.Pointer(&class)),
		0,
		0,
		digcfPresent|digcfDeviceInterface,
	)
	if set == invalidHandleValue {
		return nil, winError("SetupDiGetClassDevsW", "SetupAPI", code)
	}
	defer func() {
		ok, destroyCode := callBool(pSetupDiDestroyList, set)
		if err == nil && !ok {
			if destroyCode == 0 {
				destroyCode = errorInvalidData
			}
			err = winError(
				"SetupDiDestroyDeviceInfoList",
				"SetupAPI",
				destroyCode,
			)
		}
	}()
	for index := uint32(0); ; index++ {
		var data spDeviceInterfaceData
		data.CBSize = uint32(unsafe.Sizeof(data))
		ok, last := callBool(
			pSetupDiEnumDeviceIf,
			set,
			0,
			uintptr(unsafe.Pointer(&class)),
			uintptr(index),
			uintptr(unsafe.Pointer(&data)),
		)
		if !ok {
			if last == errorNoMoreItems {
				return paths, nil
			}
			return paths, winError(
				"SetupDiEnumDeviceInterfaces",
				"SetupAPI",
				last,
			)
		}
		var info spDevInfoData
		info.CBSize = uint32(unsafe.Sizeof(info))
		var required uint32
		ok, last = callBool(
			pSetupDiGetIfDetailW,
			set,
			uintptr(unsafe.Pointer(&data)),
			0,
			0,
			uintptr(unsafe.Pointer(&required)),
			uintptr(unsafe.Pointer(&info)),
		)
		if ok || required < 8 || last != errorInsufficientBuffer {
			return paths, winError(
				"SetupDiGetDeviceInterfaceDetailW(size)",
				"SetupAPI",
				last,
			)
		}
		buffer := make([]byte, required)
		binary.LittleEndian.PutUint32(
			buffer[:4],
			8,
		) // SP_DEVICE_INTERFACE_DETAIL_DATA_W on 64-bit Windows.
		info = spDevInfoData{CBSize: uint32(unsafe.Sizeof(info))}
		ok, last = callBool(
			pSetupDiGetIfDetailW,
			set,
			uintptr(unsafe.Pointer(&data)),
			uintptr(unsafe.Pointer(&buffer[0])),
			uintptr(required),
			uintptr(unsafe.Pointer(&required)),
			uintptr(unsafe.Pointer(&info)),
		)
		if !ok {
			return paths, winError(
				"SetupDiGetDeviceInterfaceDetailW(path)",
				"SetupAPI",
				last,
			)
		}
		chars := unsafe.Slice(
			(*uint16)(unsafe.Pointer(&buffer[4])),
			(len(buffer)-4)/2,
		)
		path := syscall.UTF16ToString(chars)
		if path == "" || info.DevInst == 0 {
			return paths, usb.Malformed
		}
		paths = append(paths, interfacePath{path: path, dev: info})
	}
}

func inspectInterface(class GUID, item interfacePath) (DeviceInfo, error) {
	instanceID, err := deviceID(item.dev.DevInst)
	if err != nil {
		return DeviceInfo{}, err
	}
	connection, err := findHubConnection(item.dev.DevInst)
	if err != nil {
		return DeviceInfo{}, err
	}
	return DeviceInfo{
		Path:          item.path,
		InterfaceGUID: class,
		InstanceID:    instanceID,
		BusID:         connection.rootBusID,
		Address:       connection.address,
		VendorID:      connection.device.VendorID,
		ProductID:     connection.device.ProductID,
		Speed:         connection.speed,
		Configuration: connection.configured,
		identity: deviceIdentity{
			devInst: item.dev.DevInst,
			parent:  connection.parent,
			port:    connection.port,
			hubPath: connection.path,
			device:  connection.device,
		},
	}, nil
}

func inspectDevice(info DeviceInfo) (DeviceInfo, error) {
	if !validGUID(info.InterfaceGUID) || info.Path == "" ||
		info.InstanceID == "" ||
		info.BusID == "" ||
		info.identity.devInst == 0 {
		return DeviceInfo{}, usb.Malformed
	}
	paths, err := enumerateInterfacePaths(info.InterfaceGUID)
	if err != nil {
		return DeviceInfo{}, err
	}
	for _, item := range paths {
		if !strings.EqualFold(item.path, info.Path) {
			continue
		}
		current, err := inspectInterface(info.InterfaceGUID, item)
		if err != nil {
			return DeviceInfo{}, err
		}
		return current, nil
	}
	return DeviceInfo{}, usb.Disconnected
}

func deviceID(devInst uint32) (string, error) {
	var size uint32
	r, _, _ := pCMGetDeviceIDSize.Call(
		uintptr(unsafe.Pointer(&size)),
		uintptr(devInst),
		0,
	)
	if uint32(r) != crSuccess || size == 0 || size > 1<<16 {
		return "", winError("CM_Get_Device_ID_Size", "CfgMgr32", uint32(r))
	}
	buffer := make([]uint16, size+1)
	r, _, _ = pCMGetDeviceIDW.Call(
		uintptr(devInst),
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(len(buffer)),
		0,
	)
	if uint32(r) != crSuccess {
		return "", winError("CM_Get_Device_IDW", "CfgMgr32", uint32(r))
	}
	return syscall.UTF16ToString(buffer), nil
}

func parentOf(devInst uint32) (uint32, uint32) {
	var parent uint32
	r, _, _ := pCMGetParent.Call(
		uintptr(unsafe.Pointer(&parent)),
		uintptr(devInst),
		0,
	)
	return parent, uint32(r)
}

func hubPathForDevNode(devInst uint32) (string, bool, error) {
	id, err := deviceID(devInst)
	if err != nil {
		return "", false, err
	}
	instance, err := utf16Pointer(id)
	if err != nil {
		return "", false, err
	}
	var size uint32
	r, _, _ := pCMGetDeviceInterfaceSize.Call(
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&usbHubInterfaceGUID)),
		uintptr(unsafe.Pointer(instance)),
		cmGetInterfacePresent,
	)
	if uint32(r) == crNoSuchDevNode {
		return "", false, nil
	}
	if uint32(r) != crSuccess {
		return "", false, winError(
			"CM_Get_Device_Interface_List_SizeW",
			"CfgMgr32",
			uint32(r),
		)
	}
	if size < 2 || size > 1<<16 {
		return "", false, usb.Malformed
	}
	list := make([]uint16, size)
	r, _, _ = pCMGetDeviceInterfaceList.Call(
		uintptr(unsafe.Pointer(&usbHubInterfaceGUID)),
		uintptr(unsafe.Pointer(instance)),
		uintptr(unsafe.Pointer(&list[0])),
		uintptr(size),
		cmGetInterfacePresent,
	)
	if uint32(r) == crNoSuchDevNode {
		return "", false, nil
	}
	if uint32(r) != crSuccess {
		return "", false, winError(
			"CM_Get_Device_Interface_ListW",
			"CfgMgr32",
			uint32(r),
		)
	}
	path := syscall.UTF16ToString(list)
	return path, path != "", nil
}

func deviceAddress(devInst uint32) (uint32, error) {
	var value, propertyType uint32
	size := uint32(unsafe.Sizeof(value))
	r, _, _ := pCMGetDevNodePropertyW.Call(
		uintptr(devInst),
		uintptr(unsafe.Pointer(&deviceAddressKey)),
		uintptr(unsafe.Pointer(&propertyType)),
		uintptr(unsafe.Pointer(&value)),
		uintptr(unsafe.Pointer(&size)),
		0,
	)
	if uint32(r) != crSuccess {
		return 0, winError(
			"CM_Get_DevNode_PropertyW(DEVPKEY_Device_Address)",
			"CfgMgr32",
			uint32(r),
		)
	}
	if propertyType != devpropTypeUint32 || size != 4 || value == 0 ||
		value > 255 {
		return 0, usb.Malformed
	}
	return value, nil
}

func findHubConnection(devInst uint32) (hubConnection, error) {
	child := devInst
	var hub uint32
	var hubPath string
	var port uint32
	found := false
	for depth := 0; depth < 32; depth++ {
		parent, code := parentOf(child)
		if code == crNoSuchDevNode {
			break
		}
		if code != crSuccess {
			return hubConnection{}, winError("CM_Get_Parent", "CfgMgr32", code)
		}
		path, ok, err := hubPathForDevNode(parent)
		if err != nil {
			return hubConnection{}, err
		}
		if ok {
			port, err = deviceAddress(child)
			if err != nil {
				return hubConnection{}, err
			}
			hub, hubPath, found = parent, path, true
			break
		}
		child = parent
	}
	if !found {
		return hubConnection{}, usb.Disconnected
	}
	root := hub
	for depth := 0; depth < 32; depth++ {
		parent, code := parentOf(root)
		if code == crNoSuchDevNode {
			break
		}
		if code != crSuccess {
			return hubConnection{}, winError(
				"CM_Get_Parent(root hub)",
				"CfgMgr32",
				code,
			)
		}
		_, isHub, err := hubPathForDevNode(parent)
		if err != nil {
			return hubConnection{}, err
		}
		if !isHub {
			break
		}
		root = parent
	}
	rootID, err := deviceID(root)
	if err != nil {
		return hubConnection{}, err
	}
	connection, err := readHubConnection(hubPath, port)
	if err != nil {
		return hubConnection{}, err
	}
	if connection.ConnectionStatus != connectionConnected {
		return hubConnection{}, usb.Disconnected
	}
	if connection.DeviceAddress == 0 || connection.DeviceAddress > 127 {
		return hubConnection{}, usb.Malformed
	}
	speed, err := usbSpeed(connection.Speed)
	if err != nil {
		return hubConnection{}, err
	}
	desc := connection.DeviceDescriptor
	if c := usb.ValidateDeviceDescriptor(desc, speed); c != usb.OK {
		return hubConnection{}, c
	}
	return hubConnection{
		path:       hubPath,
		parent:     hub,
		port:       port,
		rootBusID:  rootID,
		address:    uint8(connection.DeviceAddress),
		speed:      speed,
		configured: connection.CurrentConfigurationValue,
		device:     desc,
	}, nil
}

func readHubConnection(
	hubPath string,
	port uint32,
) (hubConnectionRecord, error) {
	handle, code := createFile(hubPath, 0, fileShareRead|fileShareWrite, 0)
	if handle == invalidHandleValue {
		return hubConnectionRecord{}, winError(
			"CreateFileW(USB hub)",
			"Win32",
			code,
		)
	}
	defer closeHandle(handle)
	return readHubConnectionHandle(handle, port)
}

func readHubConnectionHandle(
	handle uintptr,
	port uint32,
) (hubConnectionRecord, error) {
	var input [hubConnectionHeaderBytes]byte
	binary.LittleEndian.PutUint32(input[:4], port)
	output := make([]byte, 4096)
	var returned uint32
	code := deviceIoControl(
		handle,
		ioctlUSBGetNodeConnection,
		unsafe.Pointer(&input[0]),
		unsafe.Pointer(&output[0]),
		uint32(len(input)),
		uint32(len(output)),
		&returned,
	)
	if code != 0 {
		return hubConnectionRecord{}, winError(
			"IOCTL_USB_GET_NODE_CONNECTION_INFORMATION_EX",
			"Win32",
			code,
		)
	}
	if returned > uint32(len(output)) {
		return hubConnectionRecord{}, usb.AdapterFault
	}
	connection, c := decodeHubConnection(output[:returned])
	if c != usb.OK {
		return hubConnectionRecord{}, c
	}
	if connection.ConnectionIndex != port {
		return hubConnectionRecord{}, usb.Stale
	}
	return connection, nil
}

func readHubConnectionV2Handle(handle uintptr, port uint32) (superSpeed, superSpeedPlus bool) {
	var buf [hubConnectionV2Bytes]byte
	binary.LittleEndian.PutUint32(buf[0:4], port)
	binary.LittleEndian.PutUint32(buf[4:8], hubConnectionV2Bytes)
	binary.LittleEndian.PutUint32(buf[8:12], 0x07) // Usb110 | Usb200 | Usb300
	var returned uint32
	code := deviceIoControl(
		handle,
		ioctlUSBGetNodeConnectionV2,
		unsafe.Pointer(&buf[0]),
		unsafe.Pointer(&buf[0]),
		uint32(len(buf)),
		uint32(len(buf)),
		&returned,
	)
	if code != 0 || returned < hubConnectionV2Bytes {
		return false, false
	}
	ss, ssp, c := decodeHubConnectionV2(buf[:returned])
	if c != usb.OK {
		return false, false
	}
	return ss, ssp
}

func readHubDescriptor(
	hubPath string,
	port uint32,
	descriptorType, index uint8,
	length uint16,
) ([]byte, error) {
	if length == 0 {
		return nil, usb.Malformed
	}
	handle, code := createFile(hubPath, 0, fileShareRead|fileShareWrite, 0)
	if handle == invalidHandleValue {
		return nil, winError("CreateFileW(USB hub)", "Win32", code)
	}
	defer closeHandle(handle)
	return readHubDescriptorHandle(handle, port, descriptorType, index, 0, length)
}

func readHubDescriptorHandle(
	handle uintptr,
	port uint32,
	descriptorType, index uint8,
	langID, length uint16,
) ([]byte, error) {
	if length == 0 {
		return nil, usb.Malformed
	}
	buffer := make([]byte, 12+int(length))
	binary.LittleEndian.PutUint32(buffer[0:4], port)
	// USB_DESCRIPTOR_REQUEST.SetupPacket starts at offset four and is eight
	// bytes.
	buffer[4] = 0x80
	buffer[5] = 0x06
	binary.LittleEndian.PutUint16(
		buffer[6:8],
		uint16(descriptorType)<<8|uint16(index),
	)
	binary.LittleEndian.PutUint16(buffer[8:10], langID)
	binary.LittleEndian.PutUint16(buffer[10:12], length)
	var returned uint32
	code := deviceIoControl(
		handle,
		ioctlUSBGetDescriptor,
		unsafe.Pointer(&buffer[0]),
		unsafe.Pointer(&buffer[0]),
		12,
		uint32(len(buffer)),
		&returned,
	)
	if code != 0 {
		return nil, winError(
			"IOCTL_USB_GET_DESCRIPTOR_FROM_NODE_CONNECTION",
			"Win32",
			code,
		)
	}
	if returned < 12 {
		return nil, usb.ShortBuffer
	}
	count := int(returned - 12)
	if count > int(length) {
		return nil, usb.Malformed
	}
	return buffer[12 : 12+count], nil
}

func readHubDeviceStrings(
	handle uintptr,
	port uint32,
	desc usb.DeviceDescriptor,
) (manufacturer, product, serial string) {
	if desc.Manufacturer == 0 && desc.Product == 0 && desc.SerialNumber == 0 {
		return "", "", ""
	}
	langID := uint16(0x0409)
	if raw, err := readHubDescriptorHandle(handle, port, usb.DescriptorString, 0, 0, 255); err == nil {
		var langs [16]uint16
		if n, c := usb.DecodeLANGIDs(raw, langs[:]); c == usb.OK && n > 0 {
			langID = langs[0]
		}
	}
	if desc.Manufacturer != 0 {
		manufacturer = readHubStringDescriptor(handle, port, desc.Manufacturer, langID)
	}
	if desc.Product != 0 {
		product = readHubStringDescriptor(handle, port, desc.Product, langID)
	}
	if desc.SerialNumber != 0 {
		serial = readHubStringDescriptor(handle, port, desc.SerialNumber, langID)
	}
	return manufacturer, product, serial
}

func readHubStringDescriptor(handle uintptr, port uint32, index uint8, langID uint16) string {
	raw, err := readHubDescriptorHandle(handle, port, usb.DescriptorString, index, langID, 255)
	if err != nil {
		return ""
	}
	var runes [128]rune
	n, c := usb.DecodeStringUTF16(raw, runes[:])
	if c != usb.OK || n == 0 {
		return ""
	}
	return strings.TrimSpace(string(runes[:n]))
}

func firstConfiguration(
	hubPath string,
	port uint32,
	device usb.DeviceDescriptor,
	speed usb.Speed,
) (usb.ConfigView, []byte, error) {
	if device.NumConfigurations == 0 {
		return usb.ConfigView{}, nil, usb.Malformed
	}
	// The hub IOCTL requires room for the complete configuration, not a
	// header-only probe.
	raw, err := readHubDescriptor(
		hubPath,
		port,
		usb.DescriptorConfiguration,
		0,
		0xffff,
	)
	if err != nil {
		return usb.ConfigView{}, nil, err
	}
	config, c := usb.DecodeConfigDescriptor(raw)
	if c != usb.OK {
		return usb.ConfigView{}, nil, c
	}
	if config.TotalLength < 9 || int(config.TotalLength) > len(raw) {
		return usb.ConfigView{}, nil, usb.ShortBuffer
	}
	raw = raw[:config.TotalLength]
	view, c := usb.ParseConfig(raw, speed)
	if c != usb.OK {
		return usb.ConfigView{}, nil, c
	}
	return view, raw, nil
}

func usbSpeed(native byte) (usb.Speed, error) {
	switch native {
	case connectionLowSpeed:
		return usb.Low, nil
	case connectionFullSpeed:
		return usb.Full, nil
	case connectionHighSpeed:
		return usb.High, nil
	default:
		return 0, fmt.Errorf("unsupported USB connection speed %d", native)
	}
}

func isGone(err error) bool {
	if err == usb.Disconnected {
		return true
	}
	if native, ok := err.(*Error); ok {
		switch native.Code {
		case errorInvalidHandle,
			errorFileNotFound,
			errorNoSuchDevice,
			errorDeviceNotConnected,
			errorNotFound,
			crNoSuchDevNode:
			return true
		}
	}
	return false
}

const errorInsufficientBuffer = 122
