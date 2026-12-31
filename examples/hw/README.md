# Hardware qualification guides

Each directory contains an independent Go module and a complete test procedure.
Run each guide on the computer stated in its README.
No guide connects USB through SSH.

The Linux, Windows, and macOS modules contain commands that use the softusb adapters.
Cynthion has a tools-only module for its analyzer guide.
Python remains only in the independent host client and analyzer checks.

| Guide | Test computer | Check |
| --- | --- | --- |
| [Cynthion](cynthion/README.md) | Linux analysis host | USB 2.0 capture, default-off power checks, and retained capture evidence |
| [Linux FunctionFS](linux-functionfs/README.md) | Linux board with a [supported controller and kernel](linux-functionfs/README.md#equipment-and-prerequisites) | Function registration, bulk transfers and teardown |
| [Windows WinUSB](windows-winusb/README.md) | Windows with Git Bash | Discovery and device open/close |
| [macOS IOUSBHost](macos-iousbhost/README.md) | Mac with Xcode SDK | SDK build, discovery, device access and interface information |

## Start here

1. Select one guide.
2. Read its equipment, scope, and warning sections.
3. Put a complete softusb checkout on each computer that runs an example.
4. Use separate network access for SSH.
5. Select the exact physical test device and USB port.
6. Run `bash run.bash` in the selected directory.
7. Read each operation before confirmation.
8. Retain the evidence directory after the test.

The default confirmation answer is No.
The build programs use a new directory under `TMPDIR`, or the system temporary directory.
If that directory prohibits execution, select an approved executable directory with `TMPDIR`.
The scripts run `go mod tidy` in their own module before the first prompt.
This downloads the pinned Go dependencies.
The command modules use relative replacements to select softusb from this checkout.

The guides require a working terminal.
They do not install system packages, flash firmware, replace drivers, or change remote computer settings.
The FunctionFS guide generates privileged commands for separate operator review and execution.
It does not execute those commands automatically.

## Recommended order

1. Check Cynthion capture with a known independent USB device.
2. Check native Windows and macOS device access.
3. Check a dedicated Linux FunctionFS board with an independent Linux host.
4. Pair later transfer and recovery tests with captures and native logs.

Use a dedicated microcontroller vendor interface for Windows if its WinUSB binding is already approved.
An FT232H or serial adapter can have a different OS driver.
Do not change that binding to make a test pass.
Check `/sys/class/udc` and power on the board that runs the function.

## Evidence and test limits

A successful command does not qualify behavior outside that guide's scope.
A build is not execution. An open/close test is not a transfer test.
An operator observation is not an automatic measurement.
Keep native logs, host-client results, physical topology, exact versions, and packet captures together.

Each script creates a new evidence directory and prints its path.
The scripts do not upload evidence.
Capture files and device logs can contain private data. Review them before distribution.
Keep Cynthion target power off when a test ends.

See the [design index](../../DESIGN.md) and [evidence rules](../../docs/PLATFORMS.md#evidence-rules).
