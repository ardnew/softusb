//go:build js && wasm

package webusb

import (
	"fmt"
	"syscall/js"

	"github.com/ardnew/softusb/adapters/webusb/internal"
	"github.com/ardnew/softusb/host"
	"github.com/ardnew/softusb/usb"
)

type Host struct {
	state      host.State
	options    Options
	devices    map[DeviceID]js.Value
	sessions   map[DeviceID]*Session
	nextID     uint64
	domainNext uint16
	closed     bool
}

func NewHost(options Options) (*Host, error) {
	attachments := options.AttachmentCapacity
	if attachments == 0 {
		attachments = 128
	}
	interfaces := options.InterfaceCapacity
	if interfaces == 0 {
		interfaces = attachments * 32
	}
	endpoints := options.EndpointCapacity
	if endpoints == 0 {
		endpoints = attachments * 128
	}
	if attachments < 1 || interfaces < 0 || endpoints < 0 {
		return nil, fmt.Errorf("webusb: invalid host capacity")
	}
	h := &Host{
		options:  options,
		devices:  make(map[DeviceID]js.Value),
		sessions: make(map[DeviceID]*Session),
	}
	if code := h.state.Init(make([]host.AttachmentRecord, attachments), make([]host.InterfaceRecord, interfaces), make([]host.EndpointRecord, endpoints)); code != usb.OK {
		return nil, code
	}
	return h, nil
}

func (h *Host) Discover() ([]DeviceInfo, error) {
	if h.closed {
		return nil, fmt.Errorf("webusb: host is closed")
	}
	usbAPI := navigatorUSB()
	if usbAPI.IsUndefined() || usbAPI.IsNull() {
		return nil, fmt.Errorf("webusb: WebUSB is unavailable")
	}
	value, err := awaitPromise(usbAPI.Call("getDevices"))
	if err != nil {
		return nil, err
	}
	infos := make([]DeviceInfo, 0, value.Length())
	for i := 0; i < value.Length(); i++ {
		device := value.Index(i)
		id := h.idFor(device)
		infos = append(infos, DeviceInfo{ID: id})
	}
	return infos, nil
}

func (h *Host) RequestDevice(filters []DeviceFilter) (DeviceInfo, error) {
	if h.closed {
		return DeviceInfo{}, fmt.Errorf("webusb: host is closed")
	}
	usbAPI := navigatorUSB()
	if usbAPI.IsUndefined() || usbAPI.IsNull() {
		return DeviceInfo{}, fmt.Errorf("webusb: WebUSB is unavailable")
	}
	jsFilters := js.Global().Get("Array").New()
	for _, filter := range filters {
		item := js.Global().Get("Object").New()
		if filter.HasVendorID {
			item.Set("vendorId", filter.VendorID)
		}
		if filter.HasProductID {
			item.Set("productId", filter.ProductID)
		}
		if filter.HasClassCode {
			item.Set("classCode", filter.ClassCode)
		}
		if filter.HasSubclassCode {
			item.Set("subclassCode", filter.SubclassCode)
		}
		if filter.HasProtocolCode {
			item.Set("protocolCode", filter.ProtocolCode)
		}
		if filter.SerialNumber != "" {
			item.Set("serialNumber", filter.SerialNumber)
		}
		jsFilters.Call("push", item)
	}
	args := js.Global().Get("Object").New()
	args.Set("filters", jsFilters)
	device, err := awaitPromise(usbAPI.Call("requestDevice", args))
	if err != nil {
		return DeviceInfo{}, err
	}
	return DeviceInfo{ID: h.idFor(device)}, nil
}

func (h *Host) Inspect(id DeviceID) (DeviceSummary, error) {
	device, ok := h.devices[id]
	if !ok || h.closed {
		return DeviceSummary{}, fmt.Errorf("webusb: unknown device %d", id)
	}
	return summarizeJSDevice(id, device), nil
}

func (h *Host) Open(id DeviceID, opts SessionOptions) (*Session, error) {
	device, ok := h.devices[id]
	if !ok || h.closed {
		return nil, fmt.Errorf("webusb: unknown device %d", id)
	}
	if _, exists := h.sessions[id]; exists {
		return nil, fmt.Errorf("webusb: device %d already open", id)
	}
	if _, err := awaitPromise(device.Call("open")); err != nil {
		return nil, err
	}
	configuration := device.Get("configuration")
	if configuration.IsUndefined() || configuration.IsNull() {
		if _, err := awaitPromise(device.Call("selectConfiguration", 1)); err != nil {
			return nil, err
		}
		configuration = device.Get("configuration")
	}
	if configuration.IsUndefined() || configuration.IsNull() {
		return nil, fmt.Errorf("webusb: device has no active configuration")
	}
	configValue := uint8(configuration.Get("configurationValue").Int())
	deviceBytes, err := h.readDescriptor(device, internal.DeviceDescriptorSetup())
	if err != nil {
		return nil, err
	}
	if _, code := usb.DecodeDeviceDescriptor(deviceBytes); code != usb.OK {
		return nil, code
	}
	index := -1
	configurations := device.Get("configurations")
	if !configurations.IsUndefined() && !configurations.IsNull() {
		for i := range configurations.Length() {
			if configurations.Index(i).Get("configurationValue").Int() == int(configValue) {
				index = i
				break
			}
		}
	}
	if index < 0 || index > 255 {
		return nil, fmt.Errorf("webusb: active configuration descriptor not found")
	}
	configHeader, err := h.readDescriptor(device, internal.ConfigHeaderSetup(uint8(index)))
	if err != nil {
		return nil, err
	}
	total, code := internal.ParseConfigTotalLength(configHeader)
	if code != usb.OK {
		return nil, code
	}
	configBytes, err := h.readDescriptor(device, internal.ConfigFullSetup(uint8(index), total))
	if err != nil {
		return nil, err
	}
	configView, code := usb.ParseConfig(configBytes, usb.Full)
	if code != usb.OK {
		return nil, code
	}
	if configView.Value() != configValue {
		return nil, fmt.Errorf("webusb: active configuration does not match descriptor")
	}
	if h.domainNext == ^uint16(0) {
		return nil, usb.Exhausted
	}
	h.domainNext++
	attachment, code := h.state.Attach(h.domainNext, 1, usb.Full)
	if code != usb.OK {
		return nil, code
	}
	if code = h.state.ObserveConfiguration(attachment, configValue); code != usb.OK {
		_ = h.state.Detach(attachment)
		return nil, code
	}
	session, err := newSession(h, id, attachment, device, configView, opts)
	if err != nil {
		_ = h.state.Detach(attachment)
		return nil, err
	}
	h.sessions[id] = session
	return session, nil
}

func (h *Host) Close() error {
	if h.closed {
		return nil
	}
	for id, session := range h.sessions {
		if err := session.Close(); err != nil {
			return err
		}
		device := h.devices[id]
		if _, err := awaitPromise(device.Call("close")); err != nil {
			return err
		}
		h.removeSession(id, session.attachment)
	}
	h.closed = true
	return nil
}

func (h *Host) removeSession(id DeviceID, attachment usb.AttachmentID) {
	if session, ok := h.sessions[id]; ok && session.attachment == attachment {
		delete(h.sessions, id)
		_ = h.state.Detach(attachment)
	}
}

func (h *Host) idFor(device js.Value) DeviceID {
	for id, existing := range h.devices {
		if existing.Equal(device) {
			return id
		}
	}
	h.nextID++
	id := DeviceID(h.nextID)
	h.devices[id] = device
	return id
}

func (h *Host) readDescriptor(device js.Value, setup usb.Setup) ([]byte, error) {
	request := toControlSetup(setup)
	result, err := awaitPromise(device.Call("controlTransferIn", request, int(setup.Length)))
	if err != nil {
		return nil, err
	}
	if result.Get("status").String() != "ok" {
		return nil, fmt.Errorf("webusb: descriptor transfer status %q", result.Get("status").String())
	}
	return dataViewBytes(result.Get("data")), nil
}

func dataViewBytes(value js.Value) []byte {
	if value.IsUndefined() || value.IsNull() {
		return nil
	}
	length := value.Get("byteLength").Int()
	bytes := make([]byte, length)
	for i := range bytes {
		bytes[i] = byte(value.Call("getUint8", i).Int())
	}
	return bytes
}
