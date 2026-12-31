# SoftUSB

[![Go Reference](https://pkg.go.dev/badge/github.com/ardnew/softusb.svg)](https://pkg.go.dev/github.com/ardnew/softusb)

Portable, zero-dependency Go USB 2.0 protocol-stack core (host, device, and class layers) with optional OS and simulator adapters. 

Transfers are natively asynchronous under a single-owner, bounded-pool (`usb.Pool`) model — submit multiple non-blocking transfers (or pipeline with `host.Stream`), cancel explicitly, and reap completions via `Drain`/`Wait` without hidden blocking or driver detachment. 

See [Go Reference](https://pkg.go.dev/github.com/ardnew/softusb) for API documentation.

## Packages

| Package                                     | Purpose                                                                                             |
| ------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| `usb`                                       | Wire types, descriptor codecs/validators, strings, and bounded transfer pool.                       |
| `host`                                      | Managed host state, attachment generations, and streaming runtime.                                  |
| `device`                                    | Single-owner EP0 and packet-driven device protocol engine.                                          |
| `class`, `class/bot`, `class/scsi`          | HID, CDC-ACM, Mass Storage Bulk-Only Transport, and SCSI helpers.                                   |
| `adapters/{linux,darwin,windows,simulator}` | Reference host/device adapters (`usbfs`, FunctionFS, `IOUSBHost`, WinUSB, deterministic simulator). |

## Examples

| Example                                                       | Description                                                                               |
| ------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| [cmd/usbtopo](examples/cmd/usbtopo/README.md)                 | Cross-platform read-only USB topology tree (`lsusb -t` / `-v`) and descriptor linter.     |
| [hw](examples/hw/README.md)                                   | Hardware verification harnesses overview.                                                 |
| [hw/cynthion](examples/hw/cynthion/README.md)                 | Physical Linux host tests against Cynthion / Facedancer and volatile LUNA ISO bitstreams. |
| [hw/linux-functionfs](examples/hw/linux-functionfs/README.md) | Linux FunctionFS USB device-side example and host test.                                   |
| [hw/macos-iousbhost](examples/hw/macos-iousbhost/README.md)   | macOS `IOUSBHost` managed-host example.                                                   |
| [hw/windows-winusb](examples/hw/windows-winusb/README.md)     | Windows WinUSB managed-host example.                                                      |
| [control](examples/control/main.go)                           | Deterministic EP0 control and class-handler harness.                                      |
| [keyboard](examples/keyboard/main.go)                         | HID boot/report keyboard class example.                                                   |
| [serial](examples/serial/main.go)                             | CDC-ACM virtual serial device example.                                                    |
| [virtual](examples/virtual/main.go)                           | Portable-core qualification harness.                                                      |

## Documentation

[DESIGN.md](DESIGN.md) · [Contracts](docs/CONTRACTS.md) · [Platforms](docs/PLATFORMS.md) · [Compliance](docs/COMPLIANCE.md)

## SoftUSB vs. libusb

SoftUSB is a Go-native alternative to `libusb` for USB 2.0 host projects, with additional device-side, class, and simulator layers.

| Area                | SoftUSB                                                                                         | libusb                                             |
| ------------------- | ----------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| **Runtime / deps**  | Pure Go on Linux (`usbfs`) & Windows (`WinUSB`); thin cgo to macOS `IOUSBHost.framework`        | C library (`libusb-1.0`) + cgo bindings            |
| **Scope**           | USB 2.0 host, **device** (`device`, FunctionFS), class codecs (HID/CDC/BOT/SCSI), and simulator | USB 2.0/3.x host transfers only                    |
| **Driver capture**  | Non-capturing by design (never detaches OS drivers or resets devices)                           | Supports `detach_kernel_driver` and `reset_device` |
| **Windows backend** | WinUSB only (requires WinUSB interface class GUID)                                              | WinUSB, libusbK, libusb0, USBDk                    |
| **Concurrency**     | Single-owner async goroutine + explicit bounded `usb.Pool` / `host.Stream`                      | Internal locks + multi-threaded event loop         |
| **Hotplug**         | Snapshot discovery (`Discover` / `Devices`); disconnect reported on active sessions             | Hotplug callback API                               |

## AI Assistance Disclosure

This project is developed with the assistance of various generative AI coding tools and LLMs. All AI-assisted code is reviewed, tested, and maintained by the project author.
