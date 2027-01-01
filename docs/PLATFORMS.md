# Verification targets and test records

[Design index](../DESIGN.md) · [Required observations](#required-observations) · [Test records](#test-records)

## Verification targets

For a controller adapter, record the board, controller, PHY, toolchain and clock source.
Verify reset, enumeration, endpoint I/O and buffer handback on the target with an independent peer.

Run the supplied OS adapters' desktop checks on amd64 and arm64 for each system.

| System | Access required for the test |
| --- | --- |
| Linux host | sysfs, read/write access to the usbfs node and permission to claim the selected interface |
| Linux device | A USB device controller (UDC), FunctionFS, configfs and authority over the gadget and mount |
| Windows 11 | A WinUSB binding, its device interface GUID and permission to open the path |
| macOS 14 or later | Xcode SDK, cgo, IOUSBHost and permission to open the selected device |

### Evidence rules

- Record the OS, kernel or SDK, architecture, compiler, API, device, topology, speed and workload for each run.
- Separate source review, compilation, simulation, OS execution and bus measurements. Record the limits of each result.
- Run builds, lint, race checks and parser fuzzing. Measure allocations, copies, latency and capacity per workload, including sustained streams.
- Use only the authorized devices and interfaces. Get approval before changing power, firmware, permissions, drivers, bindings or media.

For operating instructions, use the [hardware guides](../examples/hw/README.md).

### Required observations

| Scenario | What to match against the capture |
| --- | --- |
| Enumeration | Descriptors, SET_ADDRESS Status at the old address and traffic at the new address |
| Control | Data and Status directions, IN termination, OUT payloads, request errors and [processing deadlines](COMPLIANCE.md#control-timing) |
| Configuration and alternate changes | Active endpoints and continued I/O on unaffected interfaces |
| Recovery | HALT, clear-HALT, toggle restart and reset recovery time |
| Cancellation and removal | Native completion, retirement and buffer handback with I/O pending |
| Reconnect | Reuse of an address or path without reviving stale handles |
| Hub traffic | Low Speed and Full Speed transfers through a High Speed hub |
| Periodic transfers | Service intervals, missed service, bandwidth use and High Speed transactions per microframe |
| Power | Suspend, resume delay and authorized wakeup |

Match logs by port, device descriptors and event order. A Linux device number need not match the address on the wire.
Record capture loss. Missing packets cannot establish timing or the absence of a transaction.
Check memory lifetime, permissions, ABI layout and electrical current outside the capture.

### Interoperability

Exercise each [host adapter](CONTRACTS.md#native-adapters) with an independent device.
Check claims, alternate settings, supported transfer types, cancellation, reconnect and idle policy.
For isochronous transfers, check WinUSB stream continuity and IOUSBHost start frames.

Test [FunctionFS](CONTRACTS.md#linux-managed-function-api) with independent Linux, Windows and macOS hosts.
Check delegated controls, Full and High Speed bulk, interrupt IN and OUT, disable, re-enable and unplug during I/O.

For each [class](COMPLIANCE.md#class-requirements), capture traffic with an OS driver and match it to the driver's results:

| Driver | Exchange to verify |
| --- | --- |
| HID keyboard | Keystrokes from a FunctionFS keyboard and LED updates from the host |
| CDC-ACM serial | Data in both directions, line settings and serial-state notifications |
| Mass storage | BOT reset recovery, access to multiple logical units, write protection and media errors |

## Test records

Each record describes one run. Its results apply to the stated role, system and workload.

| Area | Records |
| --- | --- |
| Core | [Builds](#build-selection) · [Control and transfers](#core-execution) · [Classes and simulation](#classes-and-simulation) · [Workspace](#workspace-checks) · [Modules](#module-checks) |
| Analyzer | [Cynthion and Packetry](#cynthion-and-packetry) · [CP2104 enumeration](#retained-capture-2026-10-19-utc) |
| Linux host | [usbfs](#linux-usbfs-execution-2026-10-19-utc) · [Ownership](#desktop-lifecycle-and-independent-clients-2026-10-22-utc) · [Unplug](#cynthion-physical-unplug-with-pending-bulk-in) · [Alternate settings](#cynthion-composite-isolation-and-alternate-settings) |
| Transfers | [Interrupt and bulk](#cynthion-interrupt-and-high-speed-bulk) · [Isochronous](#cynthion-isochronous-transfers) · [Streams and idle policy](#streams-and-idle-policy) |
| Desktop adapters | [Windows and macOS](#windows-and-macos-source-checks-2026-10-19-utc) · [Hardware guides](#interactive-hardware-guides) |
| Linux device | [FunctionFS](#linux-device-function-source-checks-2026-10-20-utc) · [Virtual controller](#linux-dummy_hcd-loopback) · [Pi Zero W](#raspberry-pi-zero-w-physical-loopback) · [VIM3](#vim3-functionfs-setup-and-boot-recovery) |

### Build selection

Native Linux and Windows sources are constrained to their OS and amd64/arm64; the macOS bridge requires `darwin && cgo`.
Pointer-sized Windows ABI records and their layout tests use the same Windows constraint as the native adapter.
Fixed-width ISO packet records, GUID parsing, status mapping, descriptor compilation, and other portable helpers remain available for cross-platform checks.
Build-selection assertions passed for supported native targets and excluded targets, including Linux/Windows 386 and macOS with cgo disabled.
The Windows module and its tests compile on Linux/Windows amd64, arm64, and 386 and macOS amd64/arm64; its portable tests and vet pass on Linux amd64.
These are file-selection and compilation checks, not Windows execution or Apple SDK qualification.

### Core execution

The following runs exercised the root module, not the adapters.

| Command or scenario | Observed result | Evidence limit |
| --- | --- | --- |
| `go version` | Go 1.27.0, Linux amd64 | Workstation compiler only |
| `GOTOOLCHAIN=go1.22.12 go version` | Go 1.22.12, Linux amd64 | Second compiler used for these checks |
| `go test ./...` | Pass on both compilers | Portable behavior only |
| `go run ./examples/virtual` | Pass on both; 56 checks; zero allocations/cycle over 1000 cycles | Runtime/State/Pool simulation; no physical I/O |
| `go run ./examples/control` | Pass on both; 50 checks; zero allocations/cycle over 1000 cycles | EP0 and HID/CDC/BOT control simulation; no physical controller |
| `GOARCH=386 go test ./...`; both example runs | Pass; same checks and zero allocations/cycle | Actual 32-bit Linux execution on this x64 host |
| `go test -race ./...`; `go vet ./...` | Pass | Does not permit concurrent calls to single-owner state |
| `CGO_ENABLED=0 GOOS=... GOARCH=... go build ./...` | Pass for Linux, Windows, and Darwin; amd64 and arm64 | Entire root module; no SDK, native adapter, or target execution |
| Resume-processing regression | Pass | Resume preserves processing time; repeated suspension excludes overlap |

The control executable reports address 9, configuration 1, and high-speed bulk MPS 512 in its native model.
It reports 1029 IN packets, 6 OUT packets, 1041 Status packets, and one terminating ZLP.
The measurement excludes initialization and output formatting.

| Record | Go amd64 bytes | Go 386 bytes |
| --- | --- | --- |
| RequestSlot | 160 | 100 |
| CompletionRecord | 104 | 72 |
| PacketResult | 24 | 16 |
| AttachmentRecord | 24 | 16 |
| InterfaceRecord | 32 | 24 |
| EndpointRecord | 72 | 56 |

These sizes came from the virtual executable's `unsafe.Sizeof` output.
They exclude native storage, queues, descriptors, stacks, and class state.

To repeat the checks, use the [workspace toolchain](CONTRACTS.md#modules-and-toolchain):

```sh
go test ./...
go run ./examples/virtual
go run ./examples/control
GOARCH=386 go test ./...
GOARCH=386 go run ./examples/virtual
GOARCH=386 go run ./examples/control
go test -race ./...
go vet ./...
for os in linux windows darwin; do
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build ./... || exit
  done
done
```

### Cynthion and Packetry

The [capture guide](../examples/hw/cynthion/README.md) covers connections, power control and capture.
The CP2104 capture used these versions:

| Item | Observed value |
| --- | --- |
| Packetry package version | 0.5.0 |
| Packetry build | `v0.5.0-47-g5a7f98b` |
| Packetry commit | `5a7f98b77aa00519ecf7e811c9f26c6534966d05` |
| Runtime GTK | 4.24.1 |
| Cynthion host command | Not on PATH; not required for the exercised Python path |
| Cynthion Python package / PyUSB | 0.2.5 / 1.3.1 |
| Analyzer hardware / protocol | r1.4 / 1.1; also saved in PCAPNG metadata |

In this build, `packetry-cli` starts Packetry. `--save-captures` saves analyzer self-test data.

### Retained capture: 2026-10-19 UTC

The authorized target is a CP2104 USB-to-UART device, VID:PID `10c4:ea60`.
It uses a vendor-specific interface, not CDC-ACM.
The Linux host performed normal enumeration after the approved power cycle.
No target interface was claimed by this work.
No serial data or media commands were sent by this work.

Evidence files:

- [Original PCAPNG](../evidence/cynthion/20261019-cp2104-enumeration.pcapng).
- [Control records and power log](../evidence/cynthion/20261019-cp2104-enumeration.json).
- [Portable replay result](../evidence/cynthion/20261019-cp2104-core-replay.txt).

Capture SHA256: `cd0384a9d7180cbc7850089cb1fa255a6eab0b49a68a8abb2c647173c1b6b346`.

| Observation | Result |
| --- | --- |
| Capture size | 105500 bytes |
| Hardware / protocol | Cynthion r1.4 / USB Analyzer 1.1 |
| Host | Linux 7.2.11-1-cachyos-bore-lto, amd64 |
| Target speed | Full Speed, 12 Mbps |
| Packet / event records | 2898 / 15; Packetry displays 2913 combined records |
| Control requests | 16; 13 acknowledged, 3 stalled |
| Failed requests | Three device-qualifier reads returned STALL |
| Address transition | SET_ADDRESS Status at address zero; next new-address request after 37.799617 ms |
| Configuration | Value 1; vendor interface 0; bulk OUT 0x01 and IN 0x82; MPS 64 |
| Reported interface drops | Zero; no buffer-full or capture-error stop event |
| Packet checks | No PID complement, Data CRC16, or accepted-data toggle errors found |
| Final power state | TARGET-A off; discharge on; CONTROL/AUX supplies off; capture stopped |

The qualifier STALLs agree with the full-speed-only descriptor behavior.
The address gap measures host pacing, not exact readiness at the two-millisecond boundary.
The last reset-like event follows power removal; do not count it as a separate host reset test.
Reported zero drops do not prove electrical compliance or every possible capture-loss condition.

A temporary Go program decoded the retained control data with the portable core.
It ran on Go 1.27.0 and Go 1.22.12.
It checked SETUP, device, configuration, LANGID, and UTF-16 data.
The partial configuration read returned `ShortBuffer`; the complete descriptor image passed validation.
It replayed 14 standard controls through `device.Engine` and the existing virtual native owner.
Replies matched the captured bytes, including three expected qualifier STALLs.
Two vendor requests were excluded from engine replay.
This replay tested the model, not a native softusb transfer.

### Linux usbfs execution: 2026-10-19 UTC

| Check | Observed result | Limit |
| --- | --- | --- |
| Native target | Cynthion `1d50:615b`, USB 001:007, High Speed | Analyzer CONTROL connection; not the CP2104 target |
| Discovery and open | Cached sysfs identity; native node/connection and active configuration confirmed | No implicit interface claim, reset, or configuration selection |
| Standard control | Device descriptor read; 18 bytes; USB 0200; EP0 MPS 64 | Does not qualify every standard request |
| Vendor controls | Analyzer state read; capture start/stop acknowledged | Only analyzer capture changed; target power remained off |
| Bulk IN | Success; cause 0; 8 bytes after capture start/stop | Short capture-event payload, not target-device class data |
| Cancellation | Native discard then reap; Cancelled; cause -2; zero or four partial bytes across runs | No result was visible before reap; partial bytes were retained |
| Close | Both accepted endpoint results retained after native drain and arena release | Consumer results stayed leased until explicit release |
| Reopen | Fresh attachment generation; old endpoint rejected as Stale | Reopen is not physical unplug/replug |
| Interface release | Explicit release succeeded | Unrelated composite functions were not physically tested |
| Regression execution | Race-enabled Linux tests passed | Includes simulated removal, packet-offset, retained-result, and authority failures |
| ABI | Clang 23.1.3 header assertions passed for amd64 and AArch64 object compilation | Linux usbfs UAPI; AArch64 v6.12 asm definitions and generated generic wrappers; no arm64 runtime |
| Go targets | Go 1.27.0 and Go 1.22.12 native execution; arm64 test binaries built on both | This run excluded Go 1.22.1 and arm64 execution |
| Allocation measurement | Zero allocations per real control cycle over 1000 measured runs on both compiler lines | GET_STATE submit, wait, reap, copyback, and release; excludes initialization and output |
| Final analyzer state | `0xc6`: stopped; target power off; discharge on; CONTROL/AUX supplies off | Read back through the independent GSG/PyUSB path |

The probe claimed analyzer interface zero for `GET_STATE` and capture start/stop.
One descriptor request returned STALL (`-32`); PyUSB and subsequent native reads succeeded.

Reproduce the non-destructive listing and descriptor checks from the checkout:

```sh
go run ./adapters/linux/examples/inspect
go run ./adapters/linux/examples/inspect -bus 1 -address 7
go test -race ./adapters/linux/...
```

Confirm the exact bus, address, interface, and endpoint before the optional cancellation check.
These identifiers describe the observed session, not a permanent device location.
Run it only on an approved idle IN endpoint:

```sh
go run ./adapters/linux/examples/inspect -bus 1 -address 7 -interface 0 -cancel-in 0x81
```

### Windows and macOS source checks: 2026-10-19 UTC

| Check | Observed result | Qualification limit |
| --- | --- | --- |
| Windows compiler matrix | Module, example, and native test binaries compile for amd64 and arm64 on Go 1.22.12 and 1.27.0 | No Windows binary executed |
| Packed hub decoder | Valid native record decoded; truncated and invalid descriptor records rejected | No live hub IOCTL exercised |
| Windows packet admission | Full-frame length/count boundaries and native status classification regressions passed | No native periodic submission exercised |
| Windows packet copyback | Short/error packet offsets, independent later success, and malformed-offset rejection passed | Software records, not WinUSB completion output |
| Windows lifetime regression | Native partial-result and post-close lease test compiled for both architectures | Compilation only |
| macOS callback queue and status | Portable regressions passed with race checking | No Objective-C callback or abort executed |
| macOS Go integration | Cgo generated types from the actual bridge header; module and example passed Go type checks on both compiler lines | Host LP64 check; not an Apple SDK build, ABI qualification, or native runtime test |
| Portable client smoke | Virtual and control clients passed 56 and 50 scenario checks; measured cycles remained allocation-free | Simulation does not qualify native backends |

Run the executable portable checks from the checkout:

```sh
go test -race ./... ./adapters/linux/... ./adapters/windows/... ./adapters/darwin/internal
go run ./examples/virtual
go run ./examples/control
```

Cross-build Windows source without claiming runtime verification:

```sh
GOOS=windows GOARCH=amd64 go build ./adapters/windows/...
GOOS=windows GOARCH=arm64 go build ./adapters/windows/...
```

### Linux device-function source checks: 2026-10-20 UTC

The native AIO checks ran unprivileged on the existing Linux 7.2.11 host.
Configfs was mounted, but no `/sys/class/udc` directory or FunctionFS mount was exposed.
Installed gadget modules were not loaded by this work.
No module, mount, UDC binding, permission, driver, or target-power change was performed.

| Check | Observed result | Qualification limit |
| --- | --- | --- |
| Function compilation | Vendor FS and dual-speed images emitted valid v2 streams; default examples ran | No EP0 registration or USB enumeration |
| Admission and controls | Unsupported topology/control requirements rejected; no-data OUT, short OUT, replacement, and action-once regressions passed | Modeled EP0 operations, not native USB stages |
| Lifecycle mappings | ENABLE without BIND and repeated ENABLE refresh mappings; old endpoint identities rejected | Modeled native remaps; no real disable/re-enable |
| Native AIO read | Success; 10 bytes; short-read padding retained; cancellation race retained success and stop intent | Disposable regular file, not a USB endpoint or pending USB dequeue |
| Native AIO writes | Success; 12 bytes; explicit zero-length write completed with zero bytes | No USB IN or wire ZLP qualification |
| Native rejection and close | Invalid fd rejected before acceptance; same buffer reused; close drained work and retained its Pool result | No physical removal or FunctionFS last-close test |
| Allocation measurement | Zero allocations per file-backed read cycle over 1000 measured runs on Go 1.22.1, 1.22.12, and 1.27.0 | Submit, poll/reap, copyback, handback; initialization/output excluded; not USB performance |
| ABI | Installed amd64 FunctionFS event/ioctl and legacy-AIO layout assertions passed under Clang 23.1.3 | No arm64 header/runtime qualification |
| Go verification | Race-enabled workspace checks and vet passed; core/Linux tests passed on all three compiler versions | No new Windows or macOS runtime evidence |
| arm64 | Linux packages/examples and native test binaries compiled on Go 1.22.1 and 1.27.0 | Binaries were not executed |
| Deployment safety | Native default-group model, configuration suffix, nonempty unbind store, foreign members, replacement IDs, and changed bindings checked | No privileged Create/Mount/Link/Bind/Unbind execution |

Negative native AIO errors contain no byte count; the contract does not claim zero peer-visible progress.

Run the permanent non-mutating clients and software checks:

```sh
go run ./examples/hw/linux-functionfs
go run ./examples/hw/linux-functionfs -full-speed-only
go run ./adapters/linux/gadget/examples/plan -name phase4-check -functionfs data -mount-point /run/softusb/data -vendor 0x1209 -product 1
go test -race ./adapters/linux/...
go vet ./... ./adapters/linux/...
```

The example VID/PID values are validation inputs, not authorization to deploy that USB identity.

### Desktop lifecycle and independent clients: 2026-10-22 UTC

The client was `adapters/linux/examples/lifecycle`.
It never powers devices, detaches drivers, resets devices, or changes configuration or alternate settings.
The operator controls removal and reconnection separately.
The native selectors below identify this run only; rediscover before repeating any claim.

| Scenario | Observed result | Limit |
| --- | --- | --- |
| Selected analyzer ownership | Duplicate same-Host attachment rejected Busy; separate native owner claim returned EBUSY; release allowed another owner | Selected Cynthion interface only |
| Independent clients | PyUSB/libusb and nusb 0.2.1 returned native EBUSY while Go owned the analyzer interface; matching descriptors remained readable | Standard control reads, not independent class data paths |
| Reopen and stale endpoints | Explicit generation advancement; released and prior-session endpoint identities rejected before native I/O | Same persistent Host owner |
| Permission denial | Native EACCES under a child-only Landlock write restriction and no_new_privs | No device modes, groups, or global policy changed; not a new-user installation test |
| Two attachments | Selected CP2104 and analyzer descriptors remained independently readable | No composite payload isolation claim |
| Installed driver | cp210x held the CP2104 interface; Go/nusb claims failed EBUSY without detach; pyserial identified the tty before and after reconnect | Vendor-specific CP2104, not CDC; no UART payload operations |
| Physical removal | Idle session reported Disconnected and rejected new work; analyzer peer remained readable | No accepted endpoint request was physically unplugged |
| Reconnection | Same physical port and tty name reused; old discovery snapshot rejected; new session readable | Neither kernel device-number reuse nor wire-address reuse was forced |
| Buffer handback | Completed descriptor result remained readable after close and was explicitly released | Retained completed result, not pending-removal retirement proof |

Both selected CP2104 attachments used the direct USB2 root port `/sys/bus/usb/devices/1-3`.
The kernel reported Full Speed and cp210x binding on each attachment.
This was not an external HS hub/TT or Low Speed scenario.
Cynthion TARGET-C supplied the scoped cycles; CONTROL and AUX supplies remained clear.
All cycles restored target power off in a finally path.
The final hardware readback was `0xc6`: target off and capture stopped; the CP2104 was absent.
No serial payload, successful target interface claim, driver detach, firmware, module, or global permission change occurred.

The retained [PCAPNG](../evidence/cynthion/20261022-cp2104-lifecycle.pcapng) and [native observation bundle](../evidence/cynthion/20261022-native-lifecycle.json) cover the second reconnect run.
The bundle also retains the earlier uncaptured run, independent clients, and permission scope.
Capture SHA-256: `94ef47264004d71d768fac5010201a0ed79d08ba8a2c1d18029f393074c23f64`.
The file is big-endian PCAPNG with LINKTYPE_USB_2_0 and nanosecond resolution.
Metadata identifies Cynthion r1.4 and protocol 1.1.

| Capture observation | Value |
| --- | ---: |
| File bytes | 49724 |
| USB packet records | 1324 |
| GSG event records | 26 |
| Reported dropped records | 0 |
| Invalid PID checks | 0 |
| Bad DATA CRC checks | 0 |
| Completed device-descriptor exchanges | 8 |
| Completed configuration-descriptor exchanges | 4 |
| STALL packets | 6 |

The completed descriptor exchanges include IN data followed by OUT DATA1 ZLP and ACK.
STALL packets remain in the evidence; this is not a claim that every captured request succeeded.
The decoder used the installed Packetry file and event definitions.

The native locator and wire address namespaces differed:

| Ordered CP2104 attachment | Linux usbfs node | Wire token address |
| --- | --- | ---: |
| First captured attachment | `001:018` | 19 |
| Reconnected attachment | `001:019` | 20 |

The analyzer CONTROL link returned `EPIPE` on one descriptor read. The capture covers TARGET, not CONTROL.

Race-enabled core/Linux/Windows/Darwin-helper checks and core/Linux/Windows vet passed on Go 1.27.0.
The same portable and Linux tests passed on Go 1.22.1.
Linux arm64 packages and clients cross-built on both compiler versions; those binaries did not execute.
Windows amd64/arm64 cross-builds passed.
Darwin helper race checks and Go 1.22.12 tests passed.
Header-derived cgo generation passed on Go 1.27.0 and 1.22.12; no Objective-C SDK build or native execution occurred.

Inspect the permanent client without device operations:

```sh
go run ./adapters/linux/examples/lifecycle -h
go test -race ./... ./adapters/linux/... ./adapters/windows/... ./adapters/darwin/internal
go vet ./... ./adapters/linux/... ./adapters/windows/...
```

### Cynthion physical unplug with pending bulk IN

On 2026-12-28, a race-enabled softusb `usbfs` probe (Go 1.27.5, amd64 Linux `7.4.0-1-cachyos-bore-lto`, xHCI) verified a 65-byte echo from a Full Speed Facedancer device (`610b:4653`). A second bulk IN on `0x81` stayed pending for 250 ms without an OUT payload. The operator unplugged TARGET C while CONTROL stayed connected.

The host reaped exactly one completion: `Disconnected`, zero bytes, native `ESHUTDOWN` (`-108`), no caller cancellation. The session rejected new control work. The result and original buffer remained available after close.

Reconnecting on port `1-3` changed the kernel device number from 57 to 58 and the attachment generation from 1 to 5. The same host rejected the old discovery snapshot, claim, and IN endpoint as stale. Fresh endpoints echoed 1, 31, 63, 65, and 512 bytes exactly. The original completion was still readable and was released. Disabling the fixture removed the target without disconnecting CONTROL.

This verifies Linux host removal for one pending Full Speed bulk IN, not wire-address reuse or FunctionFS device-side removal. The errno is an observation, not a portable guarantee.

### Cynthion composite isolation and alternate settings

On 2026-12-28 the same Linux host ran a race-enabled `usbfs` probe against a Full Speed Facedancer 3.1.3 device on port `1-3`. Both vendor interfaces used 64-byte bulk endpoints. Interface 0 kept `0x01/0x81`; interface 1 switched between `0x02/0x82` (alternate 0) and `0x03/0x83` (alternate 1). Replies included the receiving interface, alternate, and endpoint before the original payload.

- PyUSB/libusb held interface 0 while softusb held interface 1. Each competing claim returned `EBUSY`. Both clients verified distinct 65-byte payloads before, during, and after a `0 → 1 → 0` cycle. A pending read blocked changes and release on its own interface.
- After PyUSB released interface 0, softusb claimed both interfaces in one session. An interface 0 read stayed pending across each change on interface 1 and its 31-byte exchange, then completed with the expected tagged 65-byte payload. Cancelling a read and releasing interface 1 also left an interface 0 read usable.
- Sysfs and `GET_INTERFACE` agreed after all four changes. Old claims and both endpoint handles were stale even after returning to alternate 0. Inactive endpoints, a foreign endpoint, an undefined alternate, unclaimed interface control, and raw `SET_INTERFACE` were rejected.

The [device-filtered usbmon trace](../evidence/cynthion/20261228-composite-usbmon.txt) records four successful `SET_INTERFACE` requests and 25 bulk submissions with matching completions, including one cancellation. No submission targeted an inactive endpoint. The trace omits payloads, timestamps, and kernel pointers. It shows host requests, not wire packets.

The fixture initialized endpoint toggles at configuration. This check used distinct endpoint pairs, not a kernel class driver.

### Cynthion interrupt and High Speed bulk

On 2026-12-28, Linux xHCI on the same amd64 host enumerated the Facedancer vendor device (`610b:4653`) twice on port `1-3`. The kernel, softusb `usbfs`, and PyUSB/libusb agreed on the TARGET C speed, independently of CONTROL. softusb validated both live descriptor images. At High Speed both clients also read and checked the device qualifier and other-speed configuration.

| TARGET C and filtered host trace | Interrupt OUT `0x01` / IN `0x81` | Bulk OUT `0x02` / IN `0x82` | Exact bulk echoes per client (bytes) |
| --- | --- | --- | --- |
| [Full Speed, 12 Mb/s](../evidence/cynthion/20261228-fs-interrupt-bulk-usbmon.txt) | 64-byte packets, `bInterval=4`, 4 frames | 64-byte packets | 1, 63, 64, 65 |
| [High Speed, 480 Mb/s](../evidence/cynthion/20261228-hs-interrupt-bulk-usbmon.txt) | 64-byte packets, `bInterval=6`, 32 microframes | 512-byte packets | 1, 63, 64, 65, 511, 512, 513, 1024, 1025, 4096 |

At each speed PyUSB verified 1, 8, 31, 63, and 64-byte interrupt echoes. The race-enabled softusb probe repeated those sizes three times with three IN reads queued, refilling each released buffer. Stopping the stream cancelled all three outstanding reads. Each returned zero bytes with native `-ENOENT`, was drained and released, and a subsequent 3-byte echo passed. Facedancer logged the 513-byte High Speed bulk write as 512 + 1 bytes and the 4096-byte write as eight 512-byte packets for each client.

The device-filtered `usbmon` records show matching submissions and completions. Both interrupt intervals represent 4 ms; neither the descriptors nor these host records establish actual wire timing, missed service, or sustained throughput. This is Linux host evidence, not a High Speed FunctionFS test.

### Cynthion isochronous transfers

On 2026-12-29 the same Linux xHCI host ran independent libusb and race-enabled softusb `usbfs` clients against Cynthion r1.4 on TARGET C (`1-3`, `610b:4653`). A temporary LUNA 0.2.3 FPGA image stored four OUT packets and replayed them cyclically on IN. Interface 0 had no endpoints at alternate 0; alternate 1 enabled 64-byte ISO OUT `0x01` and IN `0x81`.

| Filtered host trace | `bInterval` | Host interval |
| --- | --- | --- |
| [Full Speed, 12 Mb/s](../evidence/cynthion/20261229-fs-iso-usbmon.txt) | 1 | 1 frame (1 ms) |
| [High Speed, 480 Mb/s](../evidence/cynthion/20261229-hs-iso-usbmon.txt) | 4 | 8 microframes (1 ms) |

At each speed the [two clients](../evidence/cynthion/20261229-iso-clients.txt) sent distinct payloads in packets of 7, 32, 13 and 64 bytes. Both verified all 116 bytes at IN offsets 0, 64, 128 and 192. softusb also checked that unused bytes in each slot retained their sentinel values.

softusb queued three four-packet IN requests, verified five completions and refilled each released buffer. On stop, the remaining three requests completed out of scheduled frame order. Each returned `Cancelled` (`-ENOENT`), zero bytes and four `IOFailure` packet results (`-EXDEV`), not proof of missed service. All eight requests retired and all three buffers were released before switching to alternate 0. The old OUT handle was stale; after reselecting alternate 1, fresh payloads passed in both directions. A mismatched total and a 65-byte packet were rejected before submission.

Each trace contains 14 ISO submissions and 14 completions across both clients, with no reported capture drops. ISO records show URB `status:interval:start_frame:error_count`, packet count, each `status:offset:length`, and total bytes. Only completions report outcomes. The traces omit payloads, timestamps and kernel pointers. They do not establish wire timing, sustained service, high-bandwidth transactions or FunctionFS support.

Both images ran from RAM without sourcing VBUS or writing flash. TARGET disconnected and CONTROL returned to the packaged Facedancer image.

### Streams and idle policy

2026-10-23 UTC, Linux amd64, Go 1.27.3.
Regressions exercise synchronous completion, partial start/refill rejection, cancellation races/retry, packet-result handback, short destinations, stale tickets, generation exhaustion, and quarantine retirement.

The native probe selected only Cynthion 001:015, 1d50:615b, interface 0, bulk IN 0x81.
TARGET-A remained unpowered. Capture was briefly enabled/stopped to generate analyzer event data, preserving every power/speed bit.
No other device interface, driver binding, configuration, alternate, sysfs policy, module, permission, or UDC binding changed.

| Check | Observed result | Qualification limit |
| --- | --- | --- |
| Native bounded queue | 1,001 three-buffer start/cancel/reap/handback cycles; 3,003 Cancelled results; zero partial bytes | Bulk analyzer endpoint, not periodic service |
| Hot-path allocation | Zero allocations per three-buffer cycle over 1,000 measured cycles | One warmup; initialization/output excluded; Linux amd64 Go 1.27.3 only |
| Successful data and refill | First ready result contained 8 analyzer-event bytes; consumer Release submitted a replacement; all four requests drained | Demonstrates real buffer reuse, not ISO timing or target class data |
| Stream totals | 3,007 retained requests and 3,007 observed completions; 3,005 non-OK cancellation results | Zero normalized misses does not prove uninterrupted bus service |
| Linux power APIs | Initial WaitForResume returned; allow/forbid file-vote ioctls succeeded with a second active vote held | No physical suspend or remote wake was induced; sysfs power/control remained on |
| Final analyzer state | 0xc6 through softusb and independent PyUSB readback; capture stopped; VBUS sources off; discharge/power-control enable preserved | No electrical current measurement or new target-link capture |
| Core and portable checks | Race tests and vet passed for core/Linux/Windows/Darwin helper packages; root golangci-lint reported zero issues | Native Windows/macOS code did not execute |
| Runnable models | Control 50 checks and virtual 56 checks passed, each with zero allocations over 1,000 measured cycles | Simulation only |
| Cross-builds | Linux core/adapter arm64, Windows core/adapter amd64/arm64, and macOS portable core amd64/arm64 compiled | Test binaries used -exec=/bin/true, not foreign execution |
| macOS Go integration | Actual bridge-header cgo generation and compilation of generated Go declarations/body passed on host LP64 | Not Objective-C compilation, Apple SDK ABI proof, or runtime qualification |

### Classes and simulation

2026-10-23 UTC, Linux amd64, Go 1.27.3. The control tests accepted zero-length HID, CDC and BOT requests with bit 7 set.

| Check | Observed result | Qualification limit |
| --- | --- | --- |
| Core | Race tests and vet passed; root golangci-lint: zero issues | Portable code only |
| Native helpers | Linux, Windows portable package, and Darwin internal race tests/vet passed | Windows native code and Apple SDK bridge did not execute |
| HID/CDC examples | Keyboard empty/key-04 reports and LED 02; serial echo, 115200/8, DTR/RTS, exact ten-byte notification | Model clients, not independent OS input/serial drivers |
| Control/ownership models | Control 50 and virtual 56 checks; each zero allocations over 1,000 cycles | Not physical timing or native class qualification |
| BOT/SCSI | All thirteen cases, wire vectors, packet staging, partial native OUT, CSW retirement/cancellation, reset failure guard, media/sense regressions passed | Software clients, not OS storage drivers |
| TCP simulator | Separate processes exercised PONG bulk IN, partial EVT interrupt with IOFailure/cause -11, successful native completion despite requested stop, ISO OK/MissedService packets totaling 96 bytes, stale-handle rejection, and disconnect drain | Synthetic driver outcomes; no bus scheduling evidence |
| Storage, read-only default | Two separate processes enumerated two LUNs, read capacities 8/4 blocks of 512 bytes, REPORT LUNS, phase-error recovery; no WRITE probe requested | In-memory model, not an OS mount |
| Storage, authorized disposable file | Server -scratch plus client -write-demo exercised WRITE(10), SYNCHRONIZE CACHE(10), READ(10) verification; LUN 1 rejected writes with residue and DATA PROTECT sense | Own temporary 4 KiB file only; both processes exited successfully and owned scratch was removed |
| Simulator | Race tests, vet, and lint passed | No foreign OS execution |
| Cross-builds | Core and simulator built for Linux/Windows/macOS amd64/arm64 with CGO disabled; Linux and Windows adapters built for both architectures | Compilation only; no Apple Objective-C SDK build |
| FunctionFS preflight | Vendor bulk registration: dual-speed descriptors 66 bytes, full-speed-only 39; strings 16; valid CDC configuration is rejected as Unsupported | No UDC binding, enumeration, or native echo execution |

Run the class examples from the repository root:

```sh
go run ./examples/keyboard
go run ./examples/serial
```

In two terminals, the read-only storage pair is:

```sh
go run ./adapters/simulator/examples/storage -mode server
go run ./adapters/simulator/examples/storage -mode client
```

For the exercised disposable-file write path, use both explicit flags:

```sh
go run ./adapters/simulator/examples/storage -mode server -scratch
go run ./adapters/simulator/examples/storage -mode client -write-demo
```

The server serves one session and exits. -image opens only an existing read-only image.
The client issues no WRITE command unless -write-demo is supplied, including negative write-protection probes.
TCP defaults to loopback and is unauthenticated: only use trusted peers.
The generic cmd/server and cmd/client examples use port 43123 and exercise the cancellation/ISO/generation paths above.

### Workspace checks

Configured lint reported zero issues for the core, Linux, Windows, Darwin helpers and simulator.
The Windows check targeted amd64 and arm64 from the Linux host.
Race tests and vet passed for all available workspace runtime packages.
Linux cleanup, file-backed native AIO, failed-open retry, and control-probe regressions passed.
Linux and Windows adapter/test sources compile for amd64/arm64; foreign test binaries were not executed.
The actual FunctionFS preflight emits 66/39 descriptor bytes and 16 string bytes; opening an ordinary /tmp directory is rejected as a non-FunctionFS mount.
An OS-owned mmap arena smoke passed native-address decoding, aligned record/payload offsets, and GC retention with race and checkptr enabled; this is not Windows VirtualAlloc execution.
No USB device, target power, driver, permission, mount, or binding was changed.

### Interactive hardware guides

ShellCheck, Bash syntax checks, and software safety regressions passed.
The real capture and host guides displayed their prompts and exited successfully after cancellation.
All four modules passed isolated dependency checks with workspace mode disabled.
Their module tools executed without a system prompt-tool executable on PATH.
The Linux command passed its descriptor preflight.
Linux and Windows command modules compiled for amd64 and arm64.
Configured workspace lint and Windows native-source lint reported zero issues.
Invalid platforms, missing local UDC support, and invalid USB selectors were rejected before device access.
These checks used a host without a UDC.
No capture, target power change, privileged setup, driver change, or native transfer occurred during these guide checks.
Software checks do not qualify the documented hardware paths.

### Module checks

The following checks passed:

- Workspace race tests, vet, and configured lint.
- Core and simulator builds for Linux, Windows, and macOS on amd64 and arm64.
- Native Linux and Windows adapter and hardware-command builds on both architectures.
- Windows native-source lint on both architectures, with zero issues.
- Isolated `go mod tidy -diff` and `go tool gum --version` in all four hardware modules.
- Control, virtual, keyboard, serial, and Linux descriptor-preflight command runs.
- Separate storage server and client runs, including two LUNs and phase-error recovery.

The hardware-module tool reported Gum v2.0.2.
No Apple SDK build, Windows or macOS native execution, or hardware operation was performed.
The Cynthion power state was not changed.

### VIM3 FunctionFS setup and boot recovery

On Khadas kernel 5.15.137 build 1.7.4, controller `ff400000.dwc2_a` accepted the gadget but reported `not attached`.
The host did not enumerate the function. The board mounted `/run` with `noexec` and exposed no `ready` attribute.
An interrupted readiness wait returned `EINTR`. The signal regression passed under the race detector.

#### VIM3 physical attempt after recovery

After an authorized eMMC reinstall, Fenix 1.7.5 booted with its stock gadget enabled.
The directly connected host enumerated the stock gadget at High Speed; the board confirmed kernel 5.15.137 and controller `ff400000.dwc2_a`, driven by `dwc_otg`.
The new FunctionFS instance still had no `ready` attribute. The kernel rejected an unregistered bind with `ENODEV`, then accepted the registered function.
The host negotiated High Speed for the Full Speed-only test gadget and could not read a configuration. No bulk transfer was verified.
The board rebooted after a kernel panic. The stock gadget returned; no test gadget or FunctionFS mount remained.
**Do not run this test on that vendor kernel.**

### Raspberry Pi Zero W physical loopback

A Raspberry Pi Zero W Rev 1.1 running Raspberry Pi OS Lite (`6.18.65+rpt-rpi-v6`, ARMv6) used the `20980000.usb` DWC2 controller in peripheral mode. The amd64 Linux host (`7.4.0-1-cachyos-bore-lto`) supplied power and data over the board's USB port; a separate GPIO UART carried the console. The FunctionFS package tests passed natively on the board.

The `1209:0001` test gadget enumerated at Full Speed (12 Mb/s) with one vendor interface and 64-byte bulk endpoints OUT `0x01` and IN `0x81`. The softusb `usbfs` and independent PyUSB clients each verified byte-for-byte echoes of 1, 31, 63, 65, and 512 bytes. Configfs reported the controller configured at Full Speed before unbind. The function exited successfully, the owned gadget and mount were removed, and the host dropped the device.

This verifies physical Full Speed vendor bulk and software-driven detach, not cable removal with pending host requests, High Speed, class functions, or periodic I/O.

### Linux `dummy_hcd` loopback

On amd64 Linux `7.3.9-1-cachyos-bore-lto` with Go 1.27.5, a configfs FunctionFS vendor-bulk gadget enumerated on the `dummy_hcd` virtual controller at Full Speed (12 Mb/s).
The softusb `usbfs` adapter read the 18-byte device descriptor, cancelled a pending IN request through discard/reap, and rejected an old endpoint after reopen.
The assigned bulk endpoints were OUT `0x02` and IN `0x81`.
softusb and the independent PyUSB/libusb client each checked complete echoes of 1, 31, 63, 65, and 512 bytes.

With an IN request still pending, unbinding retired that request with zero reported bytes and native `EPROTO` (`-71`).
The host session then reported disconnection; the result stayed readable after close.
The device disappeared from sysfs, FunctionFS exited cleanly, and the run removed its gadget, mount, and modules.
The per-request errno is an observation, not a portable unplug contract.
This verifies the Linux software path, not physical signaling, power, wire timing, or real-controller disconnect behavior.

#### Repeat the Go-only regression

Use an isolated Linux amd64 or arm64 test machine with root access, configfs mounted at `/sys/kernel/config`, and an unused `dummy_udc.0`.
Provision the `dummy_hcd`, `libcomposite`, and `usb_f_fs` modules before running the test; it neither loads nor unloads them.
For example, where these modules are not already loaded:

```sh
sudo modprobe dummy_hcd num=1 is_high_speed=0 is_super_speed=0
sudo modprobe libcomposite
sudo modprobe usb_f_fs
```

From a workspace checkout, build the test binary as your normal user and opt in only for this test:

```sh
tmp=$(mktemp -d)
go test -race -c -o "$tmp/linux.test" ./adapters/linux
sudo env SOFTUSB_TEST_DUMMY_HCD=1 "$tmp/linux.test" \
    -test.run '^TestDummyHCDLoopback$' -test.v -test.timeout=30s
rm "$tmp/linux.test"
rmdir "$tmp"
```

Without `SOFTUSB_TEST_DUMMY_HCD=1` the test skips before accessing USB resources.
With opt-in, missing prerequisites or an occupied dummy UDC are failures.
The test uses only its own gadget and FunctionFS mount, leaves module provisioning to the operator, and does not require Python or physical USB devices.

## WebUSB

Build the `adapters/webusb` package with `GOOS=js GOARCH=wasm` using Go or TinyGo. Browser support is Chromium-only. Device pairing through `RequestDevice` requires a secure context and a user gesture. Browsers block access to protected interface classes. `PowerCapabilities` is unsupported; `PeriodicCapabilities` supports Interrupt and Isochronous `IsoASAP`. `Driver.Cancel` returns `usb.Unsupported`.
