# usbtopo

Cross-platform, read-only USB topology viewer and descriptor compliance linter built on softusb (`lsusb -t` / `lsusb -v` style). It never detaches kernel drivers or captures devices.

## Install

```sh
go install ./examples/cmd/usbtopo
```

## Usage

```sh
# Indented hub/port topology tree (default)
usbtopo

# Flat lsusb-style device list
usbtopo -list

# Verbose descriptor dump, decoded strings, and usb-lint checks
usbtopo -v

# Filter by [vid]:[pid] in hex (preserves ancestor hubs in tree view)
usbtopo -d 1d50:615b -v
usbtopo -d 1d50:
usbtopo -d :615b

# Machine-readable JSON (combine with -v and/or -d)
usbtopo -v -json
```

## Flags

| Flag | Description |
| --- | --- |
| `-list` | Print a flat `Bus/Device/ID` list instead of a topology tree. |
| `-v` | Dump device/configuration/interface/endpoint descriptors, decoded strings (`iManufacturer`, `iProduct`, `iSerial`), and `usb-lint` findings. |
| `-d [vid]:[pid]` | Filter by hex Vendor ID and/or Product ID (`0x` prefix optional). |
| `-json` | Emit the (optionally filtered and linted) tree as JSON. |

## Platform Behavior

| Platform | Read-only source | Speeds | `-v` descriptors & caveats |
| --- | --- | --- | --- |
| **Linux** | `adapters/linux.Discover()` + `/sys/bus/usb/devices` | `1.5M`–`20000M` | Reads cached sysfs `descriptors`, strings, and interface `driver` symlinks unprivileged. |
| **Windows** | `adapters/windows.DiscoverHubDevices()` (`IOCTL_USB_GET_NODE_INFORMATION`, `EX`, `EX_V2`) | `1.5M`, `12M`, `480M`, `5000M`, `10000M+` | Fetches cached config and UTF-16 string descriptors from hub ports without WinUSB or admin rights; emits `usb-lint [WARN]` if a hub refuses configs. |
| **macOS** | `adapters/darwin` IOKit registry (`locationID`, device properties, strings) + non-exclusive `InspectConfig` (`IOUSBDeviceInterface`) | `1.5M`–`20000M` | Reads cached device, string, and configuration descriptors (including hubs and driver-bound devices) without opening or capturing the device. |

## Tests

```sh
go test ./examples/cmd/usbtopo/...
```
