# webtopo

Browser-based USB descriptor inspector, BOS / WebUSB / MS OS 2.0 decoder, and compliance linter built on `softusb` and `adapters/webusb`.

## Prerequisites

- **TinyGo** (recommended, produces a ~320 KB `.wasm` binary) and **`binaryen`** (`wasm-opt` in `PATH`, required by TinyGo's `-target=wasm` build).
- **Desktop Google Chrome** (or another Chromium-based browser; WebUSB is not supported in Firefox or Safari).
- Any USB device accessible to WebUSB (vendor-specific class `0xFF` or another unprotected interface class).

## Run with TinyGo and Desktop Chrome

1. From this directory (`adapters/webusb/examples/webtopo`), copy TinyGo's `wasm_exec.js` and compile `webtopo.wasm`:

   ```bash
   cd adapters/webusb/examples/webtopo
   cp "$(tinygo env TINYGOROOT)/targets/wasm_exec.js" .
   tinygo build -target=wasm -no-debug -o webtopo.wasm .
   ```

2. Serve the directory over `localhost` (WebUSB requires a secure context — `http://127.0.0.1` / `http://localhost` or `https://`):

   ```bash
   python3 -m http.server 8080 --bind 127.0.0.1
   ```

3. Open **`http://127.0.0.1:8080/`** in desktop Chrome.
4. *(Optional)* Enter a hex Vendor ID (e.g., `1209`) to filter the browser device picker.
5. Click **Pair & Inspect**, choose a USB device in Chrome's WebUSB permission dialog, and view the decoded device/configuration/endpoint tree, BOS (WebUSB + MS OS 2.0) capabilities, and lint findings.

### Platform Notes

- **Linux:** Your user needs read/write permissions on the USB device node (`/dev/bus/usb/...`, typically via a `udev` rule).
- **Windows:** The device must use the WinUSB driver (either automatically via MS OS 2.0 descriptors or bound via Zadig).
- **Protected classes:** Chrome blocks WebUSB from claiming protected interface classes (HID, Mass Storage, Audio, Video, Smart Card, Wireless); `webtopo` flags these as warnings in its lint report.

## Alternative: Build with Standard Go

```bash
cd adapters/webusb/examples/webtopo
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" .
GOOS=js GOARCH=wasm go build -o webtopo.wasm .
python3 -m http.server 8080 --bind 127.0.0.1
```

*(Note: standard Go and TinyGo ship incompatible `wasm_exec.js` files — always pair `webtopo.wasm` with the matching toolchain's `wasm_exec.js`.)*
