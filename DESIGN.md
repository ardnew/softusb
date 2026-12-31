# softusb design

softusb lets you build USB 1.1 and 2.0 host and device adapters in Go.
The core supplies USB protocol logic. Your adapter connects it to a controller or an OS USB API.

## Scope and ownership

You can use softusb on either side of the link. The host initiates transfers in both directions.
The diagram shows a system where each adapter drives its controller without an OS.

```mermaid
flowchart TB
    subgraph H["Host"]
        HA["Your application<br/>Choose interfaces and exchange data"]
        HS["softusb host core<br/>Descriptors, handles and transfers"]
        HD["Your host adapter<br/>host.Driver and controller loop"]
        HC["USB host controller (UHC)<br/>and PHY"]
        HA --- HS --- HD --- HC
    end
    subgraph D["Device"]
        DA["Your application<br/>Define functions and supply data"]
        DS["softusb device core<br/>Descriptors, EP0 and class requests"]
        DD["Your device adapter<br/>device.Hardware and controller loop"]
        DC["USB device controller (UDC)<br/>and PHY"]
        DA --- DS --- DD --- DC
    end
    HC --- Bus["USB link"]
    DC --- Bus
```

### Build an adapter

- **Board:** [connect the controller](docs/CONTRACTS.md#controller-integration) to the core. Supply the driver for the controller and its physical interface (PHY).
- **Host:** [implement `host.Driver`](docs/CONTRACTS.md#host-adapter) and report device and interface state to softusb.
- **Device:** [connect `device.Engine` to the UDC](docs/CONTRACTS.md#ep0-control-boundaries). Supply descriptors, request handlers and endpoint buffers.
- **Class:** connect [class logic](docs/CONTRACTS.md#class-consumers) to your application and the endpoints it uses.

### Outside the core

- Board firmware and controller drivers.
- USB 3.x, USB4, Type-C negotiation, Power Delivery and OTG role switching.
- Scheduling bus transactions with Go timers.

## Reference index

Each entry names the place to change a rule or record a result. Link to it instead of copying it.

### Core

| Subject | Implementation contract | USB requirement |
| --- | --- | --- |
| Modules, dependencies and builds | [Module boundaries](docs/CONTRACTS.md#modules-and-toolchain) | — |
| Sessions and access | [State and authority](docs/CONTRACTS.md#state-and-authority) | [Topology and power](docs/COMPLIANCE.md#topology-and-power) |
| Configuration and interface selection | [Descriptors and handles](docs/CONTRACTS.md#descriptors-and-host-state) | [Descriptor fields and endpoint state](docs/COMPLIANCE.md#descriptors-and-endpoint-state) |
| Control transfers | [EP0 actions and packet ownership](docs/CONTRACTS.md#ep0-control-boundaries) | [Stages](docs/COMPLIANCE.md#control-transfers) · [Deadlines](docs/COMPLIANCE.md#control-timing) |
| Submission, cancellation and handback | [Requests and leases](docs/CONTRACTS.md#requests-and-buffer-leases) · [Native memory](docs/CONTRACTS.md#native-memory) | [Packet limits](docs/COMPLIANCE.md#usb-packet-limits) |
| Interrupt and isochronous transfers | [Streams and scheduling](docs/CONTRACTS.md#bounded-streams-and-periodic-timing) | [Service and packet outcomes](docs/COMPLIANCE.md#periodic-service-and-packet-outcomes) |
| Device classes | [HID](docs/CONTRACTS.md#hid-reports) · [CDC-ACM](docs/CONTRACTS.md#cdc-acm) · [BOT](docs/CONTRACTS.md#bot-transport-and-recovery) · [SCSI](docs/CONTRACTS.md#scsi-command-and-media-safety) | [Class requests and recovery](docs/COMPLIANCE.md#class-requirements) |
| Storage limits and allocation | [Resource policy](docs/CONTRACTS.md#resource-policy) | — |

### Adapters

Use the supplied adapters directly or as references. The core does not require any of them.

- OS host: [Linux usbfs](docs/CONTRACTS.md#linux-managed-host-api) · [Windows WinUSB](docs/CONTRACTS.md#windows-managed-host-api) · [macOS IOUSBHost](docs/CONTRACTS.md#macos-managed-host-api)
- Linux device function: [FunctionFS](docs/CONTRACTS.md#linux-managed-function-api) · [configfs deployment](docs/CONTRACTS.md#explicit-linux-gadget-deployment)
- Simulation: [Host and device in separate processes](docs/CONTRACTS.md#cross-process-simulation)

### Verification

| Question | Reference |
| --- | --- |
| Which source defines a requirement? | [Specifications](docs/COMPLIANCE.md#source-baseline) · [OS APIs and capture requirements](docs/COMPLIANCE.md#native-requirements-and-checks) |
| Which systems and measurements count? | [Targets and evidence rules](docs/PLATFORMS.md#verification-targets) |
| What should a hardware test check? | [Bus traffic](docs/PLATFORMS.md#required-observations) · [Host, function and driver interoperability](docs/PLATFORMS.md#interoperability) |
| How do I run a hardware check? | [Hardware guides](examples/hw/README.md) |
| What did a test observe? | [Test records and captures](docs/PLATFORMS.md#test-records) |

## Terms

| Term | Meaning |
| --- | --- |
| Attachment | One connection of a device, from detection to removal |
| Generation | A counter that distinguishes successive uses of an identity |
| Snapshot | A read-only view of confirmed state at one point in time |
| Lease | The period when the runtime owns a buffer |
| Native retirement | The point when the controller, adapter and any OS have finished accessing the buffer and copying results back |
| Terminal result | The outcome of an accepted request |
| IN / OUT | Device to host / host to device |
| EP0 | Endpoint zero, the control endpoint |
| ISO | Isochronous transfer |
| BOT | USB Mass Storage Bulk-Only Transport |

## Writing rules

Use ASD-STE100. Give each term one meaning. Keep commands, API names and specification terms intact.
Use at most 20 words per instruction and 25 per description sentence.
Link to files using paths relative to the document that contains the link.
