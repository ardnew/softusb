//go:build windows && (amd64 || arm64)

package windows

// Query APIs take native descriptor ordinals, not USB bAlternateSetting values.
func findNativeAlternate(
	iface uintptr,
	actual byte,
) (winUSBInterfaceDescriptor, byte, uint32) {
	for index := 0; index < 256; index++ {
		descriptor, code := queryInterfaceSettings(iface, byte(index))
		if code != 0 {
			return winUSBInterfaceDescriptor{}, 0, code
		}
		if descriptor.AlternateSetting == actual {
			return descriptor, byte(index), 0
		}
	}
	return winUSBInterfaceDescriptor{}, 0, errorNoMoreItems
}
