# rp2040-bench

TinyGo RP2040 Full-Speed USB 2.01 Bulk + Isochronous throughput benchmark device (~20 KB flash, ~2 KB RAM) powered by **`softusb/device.Engine`** and **`softusb/usb`**, designed for [`webbench`](../../../adapters/webusb/examples/webbench/README.md).

## What It Demonstrates

- **`softusb/device.Engine`** running directly on an RP2040 Cortex-M0+ microcontroller with zero heap allocations on EP0 (`device.Storage` backed by fixed stack arrays).
- **`rp2040HW`** implementing `device.Hardware` (atomic `Prepare`/`Commit`/`Rollback`, `SetAddress`, `SetHalt`/`Halted`, `Frame`) directly against RP2040 `USBCTRL_REGS` + 4 KB `USBCTRL_DPRAM`.
- **`softusb/usb` BOS + WebUSB + MS OS 2.0** descriptor encoding (`usb.MarshalBOS`, `usb.WebUSBPlatformCapability`, `usb.MSOS20PlatformCapability`, `usb.MarshalMSOS20DescriptorSet`, `usb.EncodeWebUSBURL`) served automatically via `device.Engine` and `device.Handler`.

## USB Interface (`1209:50f1` — `softusb` / `RP2040 WebBench`)

- **Interface 0, Alt 0** (`bInterfaceClass = 0xFF`, zero ISO bandwidth):
  - `EP 0x01` Bulk OUT (64 B) — wire-rate sink
  - `EP 0x81` Bulk IN (64 B) — wire-rate source
- **Interface 0, Alt 1** (`bInterfaceClass = 0xFF`):
  - `EP 0x01` / `0x81` Bulk OUT/IN (64 B)
  - `EP 0x02` Isochronous OUT (256 B, `bInterval = 1`) — wire-rate sink
  - `EP 0x82` Isochronous IN (256 B, `bInterval = 1`) — wire-rate source
- **GPIO25 (Pico LED):** toggles every 1024 USB packets during active transfers.

## Build and Flash via J-Link SWD

```bash
cd examples/hw/rp2040-bench
make all    # tinygo build -target=pico -serial=none -o rp2040-bench.elf .
make flash  # flashes via JLinkExe (-device RP2040_M0_0 -if SWD) and resets
```

Verify enumeration:

```bash
lsusb -d 1209:50f1 -v
```
