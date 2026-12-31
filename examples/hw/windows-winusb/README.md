# Windows WinUSB access

## Purpose

Use this test to check native Windows device access through SoftUSB.
The test finds devices under one interface GUID.
It opens and closes one selected device.
It does not claim an interface or send bulk data.

| Technical name | Meaning |
| --- | --- |
| WinUSB | The Windows USB access API |
| GUID | The identifier for an installed device-interface class |
| Device-interface path | The Windows path for one exposed device interface |
| Git Bash | The Bash command interpreter supplied with Git for Windows |
| Evidence | The files that record a test and its results |

## Equipment

- A Windows computer that meets the [verification targets](../../../docs/PLATFORMS.md#verification-targets).
- A test device with an installed WinUSB interface.
- The exact interface GUID for that device.
- A USB data cable.
- Git Bash and the [Go version required by the workspace](../../../go.work) or later on Windows.
- A complete SoftUSB checkout on Windows.

A microcontroller with a dedicated vendor interface is a suitable test device.
Its firmware must supply a correct USB identity and the required Windows interface information.
A serial adapter does not necessarily have a WinUSB interface.

**WARNING: Do not replace the driver for a keyboard, storage device, or network device in use.**
Use an interface that the test owner approved.
If a binding change is necessary, stop this test.
Obtain separate approval for the exact device and driver change.
The script does not install a driver.

## Connections

```mermaid
flowchart LR
    W[Windows test host] --> A[Cynthion analyzer path]
    A --> D[Test device with WinUSB]
    A -. CONTROL .-> L[Linux capture host]
```

Cynthion is optional for this access test.
Without Cynthion, connect the test device directly to Windows.
With Cynthion, use the separate [capture guide](../cynthion/README.md).
SSH provides computer access. It does not connect a remote USB device to Windows.

## Procedure

1. Install the required tools through their approved distribution channels.
2. Open Git Bash on the Windows test host.
3. Go to this guide's directory in the SoftUSB checkout.
4. Run `bash run.bash`.
5. Read the stated test scope.
6. Confirm the start of the test.
7. Enter the approved interface GUID.
8. Confirm device discovery.
9. Find the exact device-interface path in the discovery output.
10. Check the device identity against the physical test device.
11. Enter that complete path without added quotation marks.
12. Confirm access to that exact path.
13. Read the native result.
14. Record any device or OS error.

The script builds a native test program before device discovery.
The Go command in this directory uses the SoftUSB Windows adapter.
The script downloads dependencies with `go mod tidy` and builds this command.
It does not use WSL or a cross-compiled Linux test.

## Results

A successful access run prints:

```text
selected session opened and closed without interface claims
```

Check that the selected path belongs to the approved device.
A successful exit does not establish correct transfers, cancellation, removal, suspend, or class-driver behavior.
Repeat the test on each required Windows architecture.
Execution under processor emulation is not proof of native execution on the other architecture.

The script creates a new evidence directory.
It saves environment information, selected values, native output, and operator observations.
It does not upload these files.
Device paths can contain private identifiers. Review the files before distribution.

## If a test fails

- If no device appears, check the GUID and the installed binding.
- If Windows denies access, record the exact error.
- If the device disconnects, repeat discovery before another access attempt.
- Do not reuse an old device path after a connection change.
- Do not detach a driver or reset a device to hide a failure.

Cancel a confirmation to stop before the next device operation.
Use Ctrl+C to stop the script.
A stopped or failed test is not a qualification pass.
