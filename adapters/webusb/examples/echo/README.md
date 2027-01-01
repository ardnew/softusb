# softusb WebUSB echo

This example requests a vendor-specific WebUSB device, claims interface 0, and
sends a short bulk OUT payload before reading the echo from bulk IN.

From the repository root, build with standard Go:

```sh
GOOS=js GOARCH=wasm go build -o adapters/webusb/examples/echo/echo.wasm ./adapters/webusb/examples/echo
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" adapters/webusb/examples/echo/
```

For older Go releases, `wasm_exec.js` may be under `$(go env GOROOT)/misc/wasm/`.

Or build with TinyGo:

```sh
tinygo build -target=wasm -o adapters/webusb/examples/echo/echo.wasm ./adapters/webusb/examples/echo
cp "$(go env TINYGOROOT)/targets/wasm_exec.js" adapters/webusb/examples/echo/
```

Serve the directory over localhost (WebUSB requires a secure context; localhost
is considered secure) and open the printed URL:


For example, with Python:

```sh
python3 -m http.server 8000
```

Then visit `http://localhost:8000/`, connect a compatible device, and inspect
the log. The device must echo data from its bulk OUT endpoint to bulk IN.
