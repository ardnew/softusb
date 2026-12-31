# Implementation contracts

[Design and terms](../DESIGN.md) · [Requirements](COMPLIANCE.md)

## Modules and toolchain

The `go` directive in [go.work](../go.work) sets the minimum Go version.
Use the module path in each `go.mod` without a major-version suffix.
The core uses only the standard library and contains no OS syscalls, cgo, MMIO, assembly, or foreign ABI assumptions.

| Module | Responsibility |
| --- | --- |
| [Core](../go.mod) | Wire formats, state, transfer ownership, control model and class protocols |
| [Linux](../adapters/linux/go.mod) | usbfs, FunctionFS and configfs |
| [Windows](../adapters/windows/go.mod) | WinUSB DLL calls |
| [macOS](../adapters/darwin/go.mod) | Objective-C bridge to Foundation, IOUSBHost and IOKit |
| [Simulator](../adapters/simulator/go.mod) | TCP transport |
| [Tools](../internal/tools/go.mod) | Development dependencies |
| [Hardware examples](../examples/hw/README.md) | One module per guide |

Native and simulator adapters import the core; the core does not import them.
Do not create empty modules.
Keep local workspace replacements out of published module files.
Hardware command modules are local checkout examples, not published libraries.
Their relative replacements permit isolated `go mod tidy` without fetching unpublished softusb versions.
Use the workspace replacement for the unpublished core requirement `v0.0.0`.

### Source and publication

Derive the implementation, tests and examples from USB specifications, controller manuals and OS contracts.
Publication requires maintainer approval.

## Controller integration

Keep board code in your adapter. Configure the port role, clocks, pins and PHY before enabling the controller.
Your adapter handles registers, interrupts, packet buffers and direct memory access (DMA).
Meet the controller's alignment and cache requirements. Stop DMA before returning a buffer to the core.

With no OS, run the [state owner](#state-and-authority) in your event loop.
Pass interrupt events to that loop. Keep interrupt handlers out of core state.
For a bare-metal build, including TinyGo, check the target's compiler, clock and [storage limits](#resource-policy) on the board.

### Host adapter

The [host state model](#descriptors-and-host-state) starts with an addressed device.
On a managed host the OS enumerates devices. On bare metal your host code handles port reset, enumeration and address assignment.
Use the `usb` codecs for SETUP packets and descriptors. Your adapter drives control transfers on EP0 and schedules bus transactions.
`host.Driver` handles transfers on bound endpoints, not enumeration.

```mermaid
flowchart TB
    A["Your application"] -->|"Submit or Cancel"| R["softusb host.Runtime"]
    R -->|"Check endpoint"| S["host.State"]
    R -->|"Reserve storage"| P["usb.Pool"]
    R -->|"Driver calls"| D["Your host.Driver"]
    D -->|"Queue work"| C["Host controller"]
    C -->|"Completion event"| L["Your event loop"]
    L -->|"Record and Retire"| P
```

1. Initialize `host.State` and `usb.Pool` with caller storage. Connect them to your [driver](../host/runtime.go) through `host.Runtime`.
2. Record [configuration and claims](#descriptors-and-host-state) after they take effect. Use `State.Bind` to get an endpoint handle.
3. Report the result using the token passed to `Driver.Submit`. Follow the [lease rules](#requests-and-buffer-leases), including on cancellation.

See the [simulated driver](../internal/sim/controller.go) and [runtime setup](../internal/sim/scenario.go) for an example without an OS USB API.

### Device adapter

Give the [EP0 engine](#ep0-control-boundaries) a `usb.Image`, a `device.Handler`, your `device.Hardware` implementation and `device.Storage`.
Route reset, suspend, resume and SETUP events from the UDC to the engine.
Use the [activation plan](#activation-and-rollback) to configure endpoints. Your adapter moves data on nonzero endpoints for the [class or vendor function](#class-consumers).

If the platform owns EP0, use its function API instead of running a second control engine.
For example, [Linux FunctionFS](#linux-managed-function-api) delivers only requests the kernel delegates.

## State and authority

Give each runtime one state owner.
Do not call core state methods concurrently.
Callbacks enqueue bounded records to the runtime owner.
Do not hold a lock that a required callback must acquire.
Do not block a callback queue while waiting for cancellation or destruction.

### Interface claims on a composite device

An application can use one function while an OS driver owns another.
In this example, the application selects alternate setting 1 on interface 1.

```mermaid
flowchart TB
    C["Active configuration"] --- A["Interface 0<br/>OS driver"]
    C --- B["Interface 1<br/>Your softusb claim"]
    B -.-> X["Alternate 0<br/>Inactive"]
    B --> Y["Alternate 1<br/>Active"]
    Y --> O["Bulk OUT 0x03"]
    Y --> I["Bulk IN 0x83"]
```

A claim names an interface. Bind endpoints from its active setting, not from the first descriptor you find.

A USB address, serial number, port, or OS path is not an attachment generation.
Bind endpoint handles to confirmed configuration, interface, alternate setting, and generation.
Invalidate affected handles after native changes.
Keep unaffected interface handles and leases valid when the native contract permits it.

Require explicit authority to claim an interface, reset a device or select a configuration.
Opening a session performs none of these actions. Do not detach drivers or release unrelated interfaces.

Check wire validity separately from native support.
Before acceptance, check current authority, native capabilities, and all required capacity.
Return `Unsupported` for topology, configuration, control or cancellation behavior the adapter cannot provide.
Do not change an image, truncate a payload or simulate success.
Preserve the native cause of permission and busy errors.

## Requests and buffer leases

`usb.Pool.Init` borrows request slots, distinct result records, and packet-result cells.
It also accepts native-unit and payload-byte quotas.
Keep this storage stable until all native work and consumer handback finish.

| Operation | Required meaning |
| --- | --- |
| `Begin` | Reserve request, result, packet, native, and payload capacity together |
| `ResolveSubmit` | Record whether the native operation accepted the request |
| `Record` | Preserve the actual native result, partial bytes, cause, and packet outcomes |
| `Retire` | Confirm that native access and copyback have stopped |
| `Peek` | Read the terminal result without returning its lease |
| `Take` | Copy packet results into sufficient caller storage, then return the lease |
| `Release` | Discard the result explicitly and return the lease |
| `Cancel` | Request stopping; do not create a terminal result |
| `StopAccepting` | Stop new reservations; do not cancel or retire existing work |

Native recording or retirement can occur before submission returns.
Result visibility requires acceptance, a terminal record, and native retirement.
Normalize early callbacks through the same reserved token.
Do not invoke a second acceptance or result path.

A native rejection creates no terminal completion and returns the reservation.
Contradictory native activity produces `AdapterFault`.
Retain any unsafe storage until native access has stopped.
An accepted request produces exactly one terminal result.
Preserve the actual result when cancellation races with completion.

A recorded but unconsumed result still consumes capacity and owns its lease.
A short `Take` destination cannot release that lease.
Overlapping buffers, stale tokens, and live reinitialization cannot overwrite accepted work.
Pending result reads return `InvalidState`; absent generations return `Stale`.
Tokens belong to their specific Pool instance.

Stop acceptance before teardown.
Request native termination, drain outcomes/callbacks, and record results before releasing native handles.
Keep required storage alive for unconsumed results.
Handle closure is not proof that all copyback has stopped.

`host.Runtime` checks current endpoint metadata before reservation.
`host.Driver.NativeUnits` declares retained native capacity.
`Submit` returns `OK` only for native acceptance.
Call the driver outside any lock needed by its completion path.
Report cancellation scope as request, pipe, interface, or session.
Do not promise isolated cancellation when native abort also stops sibling requests.

### Bounded streams and periodic timing

`host.Stream.Init` borrows opaque `StreamSlot` storage and disjoint buffer byte ranges.
It copies slice descriptors and limits each stored buffer capacity to its length.
Bind backend-specific geometry and scheduling with the submission function; do not invent a common native frame ABI.
The Stream, its Pool, and native owner remain single-owner objects.

`Start` primes the queue. A partial start or refill rejection stops admission and cancels retained requests.
Accepted requests still require native retirement, including after cancellation, reconfiguration, or removal.
Call the native Poll/Drain, then `Pump`; Pump only observes terminal Pool results.
`Next` takes one ready result into caller packet storage and returns a consumer ticket.
A short or aliased packet destination leaves the result ready for retry. Busy means no result is ready.
Use separate packet destinations when retaining multiple packet-result views.

The consumer owns the completion buffer until `Release(ticket)`; Release refills only while running.
An OUT consumer may change its held buffer before release. Never use the original views during native or ready ownership.
Do not Take or Release the Stream tokens directly through the Pool.
Tickets are scoped to their issuing Stream; stale, double, and pre-reinitialization tickets cannot release a new lease.
Generation exhaustion fails without wraparound. No initialized Stream or slot storage may be copied.

`Stop` requests cancellation only for this Stream, not global Pool shutdown.
Accepted cancellation is not repeated; rejected cancellation can be retried explicitly.
Stop and drain before deliberate native reconfiguration. Stale endpoint/refill rejection still retains other accepted work for drain.
Stopped is not drained: Snapshot Pending, Ready, and Held must all reach zero.
A contradictory rejected reservation remains quarantined until native retirement releases its Pool generation.
Its invalid result is not manufactured into a completion; LastError retains AdapterFault.

Statistics count observed request/packet outcomes once; failed counts include all non-OK results, including cancellation.
`usb.MissedService` and missed counters require explicit native scheduling evidence.
Host elapsed time, a held buffer, queue starvation, and a zero missed count do not prove bus service or its absence.
Native completion failures do not trigger implicit retries: the consumer chooses Stop or Release for a new operation.

`usb.PeriodicInterval` returns descriptor service intervals in microseconds, not a scheduling guarantee.
Decode [intervals](COMPLIANCE.md#usb-packet-limits) at the endpoint's speed.
Native `PeriodicSupport` reports implemented modes; actual speed, geometry, bandwidth, and request limits still govern admission.

`PowerSupport` distinguishes file votes, interface policy, and device policy.
Idle permission does not force suspend or control power. Do not infer wakeup support from descriptor bits.

## Native memory

A Go slice is not proof of stable native memory or DMA access.
`runtime.KeepAlive` is not a pinning operation.
Use storage that satisfies the controller or OS API and preserve its lifetime.

Keep native records and their backing storage at stable addresses until retirement.
Use integer tokens for callbacks, not retained Go pointers.

Copy ordinary borrowed data only where the native storage contract requires it.
Any explicit native-buffer lease must state its lifetime and ownership rules.
Check ABI layout on each target that crosses an OS or foreign code boundary.
Do not infer layout from a similar-looking Go struct.
See [Go cgo pointer rules](https://pkg.go.dev/cmd/cgo#hdr-Passing_pointers).

## Native adapters

### Linux managed-host API

#### One Linux host transfer

Select a device with `linux.Discover`. Keep the `linux.Host` from `linux.NewHost` across sessions to distinguish attachment generations.
This path reads a bulk IN endpoint in the active alternate setting.

```mermaid
sequenceDiagram
    participant A as Your program
    participant S as softusb Linux adapter
    participant K as Linux usbfs
    A->>S: Host.Open(device, limits)
    S->>K: Open node and confirm identity
    A->>S: Session.ClaimInterface(number)
    S->>K: Claim that interface
    A->>S: Session.Bind(claim, IN address)
    S-->>A: Endpoint handle
    A->>S: Runtime.Submit(endpoint, buffer, 0)
    S->>K: Submit read
    S-->>A: Token, not data
    loop Until this token has a result
        A->>S: Wait(timeout) or Poll()
        S->>K: Reap completions
        A->>S: Pool().Peek(token)
    end
    S-->>A: Status, byte count and buffer
    A->>S: Pool().Release(token) after use
```

Check each return value. After rejection, do not wait for a result. After cancellation, [drain the accepted request](#requests-and-buffer-leases).
See the [Linux example](../adapters/linux/examples/inspect/main.go) for timeouts, cancellation and close.

#### Access, claims, and error handling

Linux access remains subject to device-node permissions, ACLs, and LSM policy; preserve EACCES and EPERM.

For other hosts, see the [WinUSB](#windows-managed-host-api) and [IOUSBHost](#macos-managed-host-api) APIs.

`Open` checks sysfs identity, the opened node, native connection data, descriptors, and active configuration.
It requires `REAP_AFTER_DISCONNECT` and `CONNINFO_EX` capabilities.
`Limits` bounds requests, payload bytes, and isochronous packet records.
The native arena and reap output cell are allocated before submission.

`DeviceInfo.Address` is the Linux kernel device number used in the usbfs node path.
It is a native locator, not an observation of the USB token address.
`CONNINFO_EX` also reports that kernel number.
See [capture correlation](PLATFORMS.md#required-observations).

Use `ClaimInterface`, `SetAlternate`, `Bind`, and `ReleaseInterface` for explicit interface authority.
Drain affected requests before changing or releasing their interface.
Unrelated local claims remain valid.
Linux usbfs permits interface numbers below 64 on these targets.

#### Submission and reap

Use `Session.Runtime.Submit` for bulk and interrupt endpoints.
Use `SubmitControl` for control transfers and `SubmitIso` for explicit packet lengths.
Generic controls cannot bypass typed configuration, alternate, or HALT operations.
Interface and endpoint recipients require explicit local authority.
`Poll` and `Wait` perform owner-side reap, copyback, result recording, and retirement.
They can return completions together with a disconnect error; read those retained results.
`LastNativeError` preserves errno for native submission rejection.
`Poll` treats EAGAIN as no completed URBs available; ENODEV is terminal only after completed URBs are returned.
`CancelRequest` targets one URB. `EINVAL` or `ENODEV` from discard can signal a race with completion.
Reap the original URB before handback.
The adapter does not use bulk-continuation flags, which can widen cancellation effects.
`Close` stops acceptance and drains all accepted requests before releasing the native arena.

#### Scheduling and power

`PeriodicSupport` reports interrupt and both ISO directions with ASAP scheduling only.
Linux per-frame EXDEV is preserved as IOFailure with its raw cause: the kernel can use it for partial/skipped ISO work, not one unambiguous missed-service reason.
`PowerSupport` requires the native CAP_SUSPEND bit and reports IdleFileVote with resume waiting.
`SetIdleAllowed(true)` releases this usbfs file description's active runtime-PM vote.
False reacquires it and autoresumes when needed; other owners and system policy still apply.
`WaitForResume` waits for a native notification and reacquires the vote; it does not initiate remote wake or add a timeout.
It is a blocking owner operation; external resume, removal, or interruption must end a pending wait.
Opening usbfs acquires the kernel's active PM vote by default. No sysfs idle policy or VBUS source is changed.

### Windows managed-host API

`Discover` requires the installed device-interface GUID.
It confirms hub identity and decodes packed native connection records without ordinary Go struct casts.
`DiscoverHubDevices` and `DiscoverHubDevicesWithDescriptors` enumerate all hubs read-only; their `HubDevice` results cannot be passed to `Host.Open`.
`NewHost` owns persistent attachment state.
`Host.Open` reserves the logical attachment before WinUSB initialization and confirms identity again afterward.
Only the first configuration is accepted; no configuration-selection API is provided.

`Session` embeds the bulk/interrupt `Runtime`.
Use `ClaimInterface`, `SetAlternate`, `Bind`, and `ReleaseInterface` for explicit authority.
Native alternate-setting enumeration uses ordinals; state records retain actual USB alternate-setting values.
`SubmitControl` checks local interface or endpoint authority.
Raw standard OUT state changes are rejected.
`ClearHalt` uses native pipe recovery only after affected requests retire.

#### Request completion and cancellation

Each accepted request has one stable OVERLAPPED record, event, and native operation.
VirtualAlloc arenas retain native pointers; offsets use pointer arithmetic, and integer addresses are passed only at syscall boundaries.
`Poll` queries completion through the default WinUSB handle while retaining the submitting associated handle.
`ERROR_IO_PENDING` means acceptance. `ERROR_IO_INCOMPLETE` does not retire the request.
Invalid completion queries stop admission and retain native storage.
Generic native read failures are not relabeled as proven endpoint stalls.

`CancelRequest` records stop intent before native cancellation.
Endpoint abort is pipe-wide; sibling results remain native outcomes.
Control cancellation targets the individual OVERLAPPED record.
`Close` drains accepted work before unregistering buffers, releasing handles, or freeing native storage.

#### Isochronous admission and packet results

`SubmitIso` accepts IN packets. A one-millisecond notification is not a callback per microframe.

Every requested length must equal the native maximum bytes per service interval.
The total length must match the supplied buffer.
Configured Pool and packet limits also apply.

| Speed | Endpoint interval | Packet-count multiple | Maximum packets per request |
| --- | --- | --- | --- |
| Full Speed | 1 | 1 | 255 |
| High Speed | 1 | 8 | 1024 |
| High Speed | 2 | 4 | 1024 |
| High Speed | 3 | 2 | 1024 |
| High Speed | 4 | 1 | 1024 |

Other periods are rejected before native acceptance.
Fixed per-slot registrations prevent request buffers from moving during native ownership.
Each `SubmitIso` uses ASAP scheduling and an explicit `continueStream` argument.
True asks WinUSB to reject scheduling that cannot continue the prior stream without a gap.
Native rejection and its Win32 cause are preserved; there is no retry with the flag cleared or gaplessness promise.
Packet results retain independent status, actual lengths, and requested offsets.
Malformed native offsets stop admission instead of copying unrelated bytes.
Isochronous OUT returns Unsupported before acceptance.
WinUSB failed writes do not supply the exact per-packet progress required by the core contract.

Documented USBD ISO-not-accessed/late statuses become MissedService while retaining each raw Cause.
These native statuses report adapter classification, not independent proof of bus service.
`GetPowerPolicy` and `SetPowerPolicy` operate through the default Initialize handle, not an associated-interface handle.
They change device idle policy, not forced suspend, resume waiting, or wake configuration.

### macOS managed-host API

`NewHost`, `Devices`, `Inspect`, `InspectConfig`, and `Open` use persistent state and exact IORegistry service identities.
Open, inspection, and claims do not request capture or automatic device seizure.
The logical domain identifies a namespace, not a physical bus number.
Sandboxed applications need the USB entitlement. Preserve access and entitlement failures.

`NativeBufferLengths` fixes native data capacities at open.
Requests must match a configured length; native data is not resized during transfer ownership.
`Runtime()` supplies bulk/interrupt submission.
Use `Interfaces`, `ClaimInterface`, `SelectAlternate`, `BindEndpoints`, and `ReleaseInterface` for explicit authority.
`Configure` observes confirmed native configuration changes.
`SubmitControl` enforces local authority and rejects raw standard OUT state changes.
`ClearHalt` requires affected requests to retire before native recovery.

#### Callback lifetime and cancellation

Callbacks enqueue bounded integer records; they do not mutate the portable owner state.

The owner calls `Drain` to record and retire completed work.
Native objects, data, frames, and callback identities remain alive through callback drain.
Native queue synchronization precedes destruction.
Removal stops admission and drains accepted callbacks before state detachment.

`CancelRequest` records stop intent; pipe abort can affect sibling requests.
Control abort affects the native EP0 request set.
`LastCancelScope` reports these broader effects.
Native IOReturn causes remain available separately from portable status.

#### Isochronous and idle policy

`SubmitIso` takes explicit packet lengths and a native first-frame value.

The first-frame value passes through unchanged.
Zero selects next-frame behavior only where Apple documents that controller behavior.
`CurrentFrame` reads the native USB frame number excluding microframes; it is not a host-clock estimate.
`IdleTimeout(claim)` and `SetIdleTimeout(claim, seconds)` query/set the claimed interface's native idle delay.
The capability scope is IdleInterfacePolicy, not a device-wide policy API.
Native frame, idle, and cause output cells are session-owned; no per-query output cell allocation is needed.
Do not classify Apple CI-message values as per-frame missed-service IOReturns.
Per-frame IOReturn remains in Cause. No resume-wait or remote-wake operation is advertised.

### Linux managed-function API

#### Descriptor admission

`functionfs.Compile` accepts full canonical configuration images for Full Speed and optional High Speed.
It exports independent FunctionFS v2 descriptor and UTF-8 string streams.
Function-owned strings must fit 126 UTF-16 code units without truncation.
Malformed UTF-8 and embedded NUL bytes are rejected.
The configuration header is a container, not a function-owned descriptor or string namespace.
The parent gadget supplies device identity, configuration attributes, power, speed, and device strings.

Admitted interfaces are dense local numbers with alternate zero.
Vendor interfaces and the native nine-byte HID extension are supported.
Only ordinary bulk and interrupt endpoints are admitted, with at most 30 endpoints.
IAD, CDC extensions, unknown extensions, and isochronous topology are rejected before registration.
Full and High Speed endpoint order, addresses, and transfer types must match.
No virtual-address or all-recipient-control flag is enabled.

#### Session open and event lifecycle

`functionfs.Open` requires a fresh caller-owned FunctionFS mount and exclusive lifecycle ownership.

It checks the filesystem, locks EP0, registers descriptors and strings, then opens ordinal endpoint files.
`Options` reserves request, transfer, and control storage before registration.
If cleanup fails and native resources remain owned, `Open` returns a nonnil Session alongside the error.
The caller must retain it and retry `Close`; primary and cleanup errors remain inspectable with `errors.Is`.
Successful AIO context destruction is recorded before unmapping, so a cleanup retry never destroys the same context twice.

Call `Session.NextEvent` from registration through [unbind](#explicit-linux-gadget-deployment). Dispatch each record before reading another.
The [bulk example](../examples/hw/linux-functionfs/main_linux.go) has no control handler and passes `nil` to `Service`.

```mermaid
flowchart TB
    E{"NextEvent"}
    E -->|ENABLE| M["Endpoints: get fresh handles"]
    M --> I["Submit endpoint buffers"]
    I --> P["Poll and consume results"]
    E -->|SETUP| S["Service: dispatch to your Handler"]
    E -->|DISABLE or UNBIND| X["Stop submitting and discard old handles"]
    X --> R["Collect outstanding results"]
```

The control and endpoint paths share one session. Finish [control processing](#managed-control-boundaries) before reading the next event.
Use [endpoint I/O](#endpoint-io-and-retirement) for bulk and interrupt data, not `Service`.
ENABLE can replace earlier events, so it does not require an observed BIND.
Disable, unbind, and repeated enable invalidate endpoint epochs and drain accepted work.
`Endpoints` returns confirmed physical descriptors and interfaces with local generation-bound identities.
Interface reverse mapping and native endpoint descriptors are refreshed on activation.
Endpoint-number reverse mapping is not used.
The backend does not invent string remapping, physical speed, bus reset, or device address events.

#### Managed control boundaries

`Service` accepts a managed `Handler`, not `device.Handler`.
`Control` handles local-interface class/vendor requests and delegated IN interface descriptors.
`ReceivedOUT` is a non-failing notification after the native OUT exchange.
It receives only the reported actual payload, including short input.
It cannot veto Status; requirements containing `usb.RejectOUTBeforeStatus` are rejected by Compile.
Kernel translation loses high interface-index entity bits; endpoint-recipient controls are rejected as ambiguous.

IN replies use native EP0 write; OUT and no-data OUT requests use read.
`Reject` uses the wrong-direction native operation and requires EL2HLT as stall evidence.
EIDRM and EINTR remain distinct native errors, not successful acknowledgments.
After an error, native pending-state probing prevents event reads from consuming control payload.
An applied handler action is not called again to retry that exchange.

#### Endpoint I/O and retirement

`Submit` uses stable mmap AIO records and payload storage, with one native operation per Pool request.

OUT endpoints read host data; IN endpoints write device data.
OUT buffers must be nonempty multiples of the active native maximum packet size.
Zero-length IN writes are explicit; no implicit terminator is added.
Drain eventfd notifications before reading the AIO completion ring so new wakeups remain visible.
`Poll` observes terminal AIO, performs copyback, records results, and retires native ownership.
`Wait` observes lifecycle or completion readiness without consuming SETUP.
Blocking readiness waits retry EINTR without extending a finite timeout.
This does not retry EP0 control actions or convert their native errors into successful acknowledgments.
Cancellation intent never replaces a terminal event or a racing successful result.
Negative native AIO results supply an errno but no byte count.
Such results retain the negative Cause and report Bytes zero, not proof that a peer observed no data.

### Explicit Linux gadget deployment

#### Configfs creation and binding

`gadget.New` validates selected names, USB identity, strings, power attributes, speed, and paths without mutation.
The mount root and configfs gadget root must already exist.
The helper creates only a new gadget and a new FunctionFS mountpoint.
It does not modify a preexisting gadget or run module-loading commands.
An explicit function creation can invoke the kernel's normal function-module autoload behavior.
Use kernel-created default groups. Encode configuration values in directory suffixes and empty attribute stores with a newline.

```mermaid
sequenceDiagram
    participant D as Deployment
    participant F as Your function
    participant K as Linux
    D->>K: Deployment.Create and Mount
    F->>K: functionfs.Open registers the function
    D->>K: Deployment.Link and Bind to selected UDC
    K-->>F: ENABLE on configuration selection
    F->>K: Service requests and transfer data
    D->>K: Deployment.Unbind
    K-->>F: UNBIND
    F->>F: Drain and close the session
    D->>K: Deployment.Close
```

Bind requires registered descriptors, the exact selected UDC, and no existing owner of that controller.
If the kernel has no FunctionFS `ready` attribute, the UDC write is the readiness check and its error is returned to the caller.
Other controllers and unrelated gadgets are not released.
`Session.Close` refuses a still-bound function because last-close can affect composite registration.

#### Owned teardown

Deployment teardown checks owned identities, composite membership, the selected binding, and mount IDs.
Foreign members, replacement resources, stacked mounts, and native busy errors stop teardown.
There is no recursive deletion, lazy unmount, driver detach, or automatic controller selection.

## Descriptors and host state

`usb.Setup` and descriptor codecs use caller storage.
`ParseConfig` returns a borrowed `ConfigView`.
It preserves unknown descriptors, known extensions, and bytes beyond `wTotalLength`.
Incomplete input does not become a valid complete configuration.
`ValidateGeneratedConfig` rejects invalid generated layout.
Check endpoint address collisions only among settings that can be active together.

`usb.Image` keeps descriptor indexes, configuration values, LANGIDs, and localized UTF-16 strings separate.
Validate the image before export.
Keep all referenced arrays unchanged during use.

`usb.AdmitConfig` and `AdmitView` check native restrictions separately from wire rules.
Current configuration, claims, and mappings are generation-bound observations.
They are not permanent capability bits.

`host.State.Init` borrows attachment, interface, and endpoint arrays.
`Attach` records a nonzero address and speed. It does not send `SET_ADDRESS`.
`ObserveConfiguration`, `ObserveClaim`, and `ObserveAlternate` record confirmed native success.
Detach invalidates current state but does not fabricate results for accepted requests.
Do not copy or externally alter an initialized State.

## EP0 control boundaries

The [control example](../examples/control/main.go) uses a [simulated controller](../internal/sim/control.go).

```mermaid
flowchart TB
    O["Your controller loop"] -->|"Setup, Ready, Complete"| E["softusb device.Engine"]
    E -->|"Next returns a packet and token"| O
    E -->|"Class and vendor requests"| H["Your device.Handler"]
    E -->|"Address, activation and halt actions"| W["Your device.Hardware"]
```

Implement the [hardware and handler interfaces](../device/control.go). The loop moves packets. The handler chooses the reply.
`device.Engine.Init` borrows the image, handler, hardware and storage for the engine's lifetime.
Current and proposed interface/endpoint arrays must not overlap.
Reply scratch and OUT staging must not overlap live native buffers.
Keep the Engine stable and use one owner.

| Operation | Boundary |
| --- | --- |
| `Setup` | Abort and retire old EP0 work; validate and dispatch the new request |
| `Next` | Lend one packet with its epoch/sequence token and required DATA PID |
| `Ready` | Record when the native controller can transact that packet |
| `Complete` | Report its result after native retirement and OUT copyback |
| `Poll` | Check processing deadlines and recovery boundaries |
| `Reset` / `Disconnect` | Apply their own state changes after native EP0 retirement |
| `SetSuspended` | Preserve the underlying address/configuration state while controlling progress |

Use an increasing microsecond clock.
Successful `Complete` requires `Ready` for the same token.
Native rejection can complete with an error before readiness.
Reject stale tokens without changing current state.

### Readiness and data

Use the time the controller could transact, not the time the caller noticed completion.
`Ready` pauses the [processing clock](COMPLIANCE.md#control-timing) while the host owns the wait.
Restart the IN deadline after each transmission. OUT shares one budget across Data and Status.

Borrowed IN data can exceed scratch capacity. Follow the [control transfer rules](COMPLIANCE.md#control-transfers) for termination.
Check the OUT disposition and capacity before Data. Deliver the exact declared payload to the consumer.

### Activation and rollback

`Hardware.Prepare` receives the complete proposed endpoint set.
It reserves all required resources and leaves old hardware unchanged.
`Commit` installs that set before ordinary-request Status.
A failed install requires restoration through `Rollback`.
Failed restoration faults the Engine.
Never acknowledge software-only configuration state.

Apply the [endpoint reset rules](COMPLIANCE.md#descriptors-and-endpoint-state) to the affected interfaces.
`AbortControl` returns `OK` only after all old native references and copyback have stopped.
Read HALT from hardware. Call `SetAddress` at the boundary defined by [USB-05](COMPLIANCE.md#control-transfers).
TEST_MODE requires real support before acceptance and physical entry after Status.
Its high-speed admission covers Default, Address, and Configured states.

## Class consumers

A class defines what the bytes mean. Your program moves those bytes through the transport.
Class support alone does not make a profile valid for [FunctionFS](#descriptor-admission).

### Shared handler and storage rules

Handlers return `NoData`, `DataIN`, or `DataOUT`.
They do not perform hidden EP0 I/O.
IN replies borrow unchanged storage.
OUT consumers must not retain their input.

### HID reports

The [keyboard example](../examples/keyboard/main.go) supplies the report descriptor, buffers and two callbacks.
It calls the class directly. In a device function, the endpoint loop connects those calls to USB.

```mermaid
sequenceDiagram
    participant L as Your endpoint loop
    participant H as softusb class.HID
    participant A as Your keyboard
    L->>H: ReadInterruptIn(now, packet)
    H->>A: ReadReport
    A-->>H: Key state
    H-->>L: Length, ready flag and status
    opt Report ready
        L->>L: Submit IN packet
    end
    L->>H: WriteInterruptOut(received LED report)
    H->>A: WriteReport
    A->>A: Update LEDs
```

IN and OUT reports are independent. An LED report is not an acknowledgement of a key press.
Numbered reports include the ID on the wire, not in the stored payload.
Validate declared lengths and IDs before receiving OUT data.
Commit report state only after consumer success.
Validate report layouts with the bounded HID item parser before activation. Its scope is structure, IDs, and lengths, not complete usage semantics.
Interrupt IN chooses changed/idle-due reports; idle units are 4 ms. Boot keyboard/mouse traffic uses its declared boot layout.
Do not synthesize an endpoint short packet from an undersized intermediate staging buffer.

### CDC-ACM

Validate line coding and consumer support against the [CDC requirements](COMPLIANCE.md#class-requirements).
Failed line-coding consumption does not change state.
Reset deasserts supported control lines and preserves line coding.
`CDCData` forwards bounded bulk buffers to consumers and preserves bytes returned with an error.
`NextNotification` encodes `SERIAL_STATE` for the communication interface.
Retain encoded notification storage through native retirement; encoding and clearing transient state do not prove host receipt.

### BOT transport and recovery

`class/bot` checks [BOT-01 through BOT-03](COMPLIANCE.md#class-requirements), including reserved fields and LUN bounds.
Only intended OUT bytes reach commands; the transport discards excess host data.
Short IN and native failure retain actual bytes/causes. A CSW must retire before another CBW can start.
Phase errors abort the command, not successful media completion. Phase-error CSW residue is not meaningful.
Class Reset stops native work. Failed recovery blocks new commands and reinitialization until recovery succeeds.
The synchronous BOT client requires its Link to return only after native retirement; it performs the mandated CSW-STALL retry and ordered recovery.

### SCSI command and media safety

`class/scsi` implements a declared command subset, not blanket SPC/SBC conformance:
INQUIRY and VPD 00/80/83, TEST UNIT READY, fixed REQUEST SENSE, REPORT LUNS, MODE SENSE(6), neutral MODE SELECT(6),
READ CAPACITY(10), READ(10), WRITE(10), and SYNCHRONIZE CACHE(10). Unsupported commands/fields produce SCSI failure and sense, not invented USB failure.
LUNs are contiguous, zero-based, independently sensed, and identified with unique serials. Geometry is captured at initialization; Prepare performs no media I/O.
Default memory/file media are read-only. Writable constructors are explicit; existing files are never created or truncated by file-media openers.
Writes already completed before abort are not rolled back. Media errors and partial progress remain observable.
Never write storage unless the caller explicitly selected a disposable target.

## Cross-process simulation

The [storage example](../adapters/simulator/examples/storage/main.go) connects a host client to a device without a USB controller.
The application supplies the transport bindings and the media for each logical unit.

```mermaid
flowchart LR
    subgraph Client["Host process"]
        direction TB
        C["bot.Client"] --> L["Your bot.Link"] --> T["Simulator client"]
    end
    subgraph Server["Device process"]
        direction TB
        S["Simulator server"] --> D["Your storage target"]
        D --> B["BOT transport"] --> Q["SCSI commands"]
        Q --> M["Media by logical unit"]
    end
    Client <-->|TCP| Server
```

`adapters/simulator` is a separate stdlib-only TCP module, versioned on the wire and bounded by startup frame/payload/packet/claim capacities.
Use only trusted peers; it has no authentication or encryption and defaults to loopback. One session has one logical owner and at most one accepted transfer.
The simulator uses the [request and lease rules](#requests-and-buffer-leases).
Disconnect waits for accepted work to retire before acknowledgement.
Storage examples require both `-scratch` on the server and `-write-demo` on the client for writes.

## Resource policy

Size caller storage before startup. Include alignment, native records, queues and stacks. Count each payload allocation once.
Do not start a goroutine per transfer.
On lifecycle queue overflow, record a rescan or failure. A rescan cannot recover [completion records](#requests-and-buffer-leases).

These desktop budgets are sizing targets, not guaranteed capacity. Caller budgets and native limits determine admission.

| Resource | Desktop target |
| --- | --- |
| Runtime domains | 4 |
| Attachments | 128 |
| Configurations / interfaces / alternate settings | 256 / 1024 / 2048 |
| Active endpoint handles including EP0 | 1024 |
| Requests / terminal records | 256 / 256 |
| Isochronous packet results | 4096 |
| Descriptors | 512 KiB total, subject to each configuration's 16-bit length |
| Control OUT staging | 4096 bytes per engine |
| Lifecycle records | 256 |
| Native payloads | 4 MiB |
