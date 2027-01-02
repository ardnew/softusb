# webbench

Browser-based pipelined Bulk and Isochronous USB throughput benchmarker built on `softusb` (`usb.Pool` + `host.Stream` + `adapters/webusb`) in TinyGo Wasm (~380 KB).

## Features

- **Bounded async pipelining (`usb.Pool` + `host.Stream`):** Configurable queue depth (**1–16** in-flight transfers) and payload sizes (**64 B – 64 KB** for Bulk; **1–32 packets** for Isochronous).
- **Auto-discovery:** Reads the active configuration descriptor and lists all Bulk IN/OUT and Isochronous IN/OUT endpoints (automatically selecting the required alternate setting for ISO).
- **Live telemetry:** Real-time MB/s, transfers/s, inline SVG throughput sparkline, and log-spaced completion latency histogram (`p50` / `p95` / `p99`) plus per-packet ISO OK/error counts.

## Prerequisites

- **TinyGo** and **`binaryen`** (`wasm-opt` in `PATH`).
- **Desktop Google Chrome** (or another Chromium-based browser).
- A vendor-class (`0xFF`) Bulk/ISO USB target — e.g., the included [`examples/hw/rp2040-bench`](../../../../examples/hw/rp2040-bench/README.md) firmware on an RP2040, a Linux FunctionFS gadget, or a Facedancer echo gadget.

## Run with TinyGo and Desktop Chrome

1. Build `webbench.wasm` and copy TinyGo's `wasm_exec.js`:

   ```bash
   cd adapters/webusb/examples/webbench
   cp "$(tinygo env TINYGOROOT)/targets/wasm_exec.js" .
   tinygo build -target=wasm -no-debug -o webbench.wasm .
   ```

2. Serve over `localhost` (WebUSB requires a secure context):

   ```bash
   python3 -m http.server 8080 --bind 127.0.0.1
   ```

3. Open **`http://127.0.0.1:8080/`** in desktop Chrome.
4. Enter a hex Vendor ID filter (defaults to `1209` for `rp2040-bench`, or clear to show all devices) and click **Pair Device**.
5. Pick an **Endpoint / Mode** (Bulk IN, Bulk OUT, ISO IN, or ISO OUT), adjust **Queue Depth** (1–16) and **Payload Size** (64 B – 64 KB), and click **Start**.

### Linux Permissions

Chrome needs read/write access to the USB device node (`/dev/bus/usb/...`). For `rp2040-bench` (`1209:50f1`), add a `udev` rule:

```udev
SUBSYSTEM=="usb", ATTR{idVendor}=="1209", ATTR{idProduct}=="50f1", MODE="0666"
```

## Alternative: Build with Standard Go

```bash
cd adapters/webusb/examples/webbench
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" .
GOOS=js GOARCH=wasm go build -o webbench.wasm .
python3 -m http.server 8080 --bind 127.0.0.1
```
