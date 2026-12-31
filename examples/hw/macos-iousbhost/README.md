# macOS IOUSBHost access

## Purpose

Use this test to build and execute the native SoftUSB macOS adapter.
The test lists device registry IDs.
It opens one selected device and reads its active configuration information.
It closes the device without an interface capture operation.

| Technical name | Meaning |
| --- | --- |
| IOUSBHost | The macOS USB access framework |
| SDK | The software development kit for the selected macOS target |
| Registry ID | The IORegistry identifier for one current device entry |
| cgo | The Go interface to C code |
| Evidence | The files that record a test and its results |

## Equipment

- A Mac that meets the [verification targets](../../../docs/PLATFORMS.md#verification-targets).
- A test USB device that the test owner approved.
- A USB data cable.
- The [Go version required by the workspace](../../../go.work) or later on macOS.
- Apple developer tools with a macOS SDK and Clang.
- A complete SoftUSB checkout on macOS.

Use a dedicated test device.
Do not select a keyboard, storage device, or network device in use.
An OS driver can prevent access to a device.
Root access is not a general solution to device ownership restrictions.

## Connections

```mermaid
flowchart LR
    M[macOS test host] --> A[Cynthion analyzer path]
    A --> D[Approved test device]
    A -. CONTROL .-> L[Linux capture host]
```

Cynthion is optional for this access test.
Without Cynthion, connect the device directly to the Mac.
With Cynthion, use the separate [capture guide](../cynthion/README.md).
SSH provides computer access. It does not connect a remote USB device to macOS.

## Procedure

1. Install the required tools through their approved distribution channels.
2. Select the approved Apple developer tools installation.
3. Open a terminal on the Mac.
4. Go to this guide's directory in the SoftUSB checkout.
5. Run `bash run.bash`.
6. Read the stated test scope.
7. Confirm the start of the test.
8. Confirm device discovery.
9. Compare the discovery output with the IORegistry USB information.
10. Identify the approved device by its physical port, product, and USB identity.
11. Enter that device's registry ID in decimal.
12. Enter a short description of the selected device.
13. Check both selected values.
14. Confirm access to that exact device.
15. Read the native result.
16. Record the observed behavior.

The Go command in this directory uses the SoftUSB macOS adapter.
The script downloads dependencies with `go mod tidy` and builds this command.
It enables cgo only for the build command.
It does not install system packages, change a device configuration, or capture an interface.
The script uses the active SDK. It does not change the system developer-tool selection.

IORegistry can display registry IDs in hexadecimal.
The test program displays decimal IDs.
Use another terminal for conversion when necessary:

```sh
read -r -p 'Selected hexadecimal registry ID: ' HEX_ID
printf '%u\n' "$HEX_ID"
```

Use only the ID for the approved physical device.

## Results

A successful run prints active-configuration information.
If a configuration is active, it also prints the interface descriptors.
Check that these results agree with the selected device.

A successful build checks the native bridge against the installed SDK.
A successful access run does not establish transfer, cancellation, removal, suspend, or class-driver behavior.
Repeat the test on each required processor architecture.
A translated Intel process on Apple Silicon does not qualify native arm64 execution.

The script creates a new evidence directory.
It saves OS, compiler, SDK, selected values, native output, and operator observations.
IORegistry output can contain private identifiers. Review the files before distribution.
The script does not upload evidence.

## If a test fails

- If `xcrun` cannot find the SDK or Clang, repair the approved developer-tool installation.
- If compilation fails, retain the complete compiler output.
- If access fails, record the exact native error and the active OS driver.
- If the device reconnects, repeat discovery before another access attempt.
- Do not capture an interface or remove its driver to hide a failure.

Cancel a confirmation to stop before the next device operation.
Use Ctrl+C to stop the script.
A stopped or failed test is not a qualification pass.
