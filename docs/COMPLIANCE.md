# USB and platform requirements

[Design index](../DESIGN.md) · [Implementation contracts](CONTRACTS.md) · [Test records](PLATFORMS.md#test-records)

## Source baseline

| Key | Exact source |
| --- | --- |
| U2 | USB 2.0, 2000-04-27; [official 2025-06-03 archive](https://www.usb.org/sites/default/files/usb_20_20250603.zip) |
| U2-E | Same archive; December 2000 and May 2002 errata |
| U2-IAD | Same archive; `InterfaceAssociationDescriptor_ecn.pdf` |
| U2-STR | Same archive; `UnicodeECN.pdf`, 2005-02-21 |
| U2-PWR | Same archive; Suspend Current and Connect Timing ECNs |
| HID | [HID 1.11](https://www.usb.org/sites/default/files/hid1_11.pdf), 2001-06-27 |
| CDC | [Official CDC archive](https://www.usb.org/sites/default/files/CDC1.2_WMC1.1_012011_0.zip); consolidated CDC 1.20 through 2025-04-03 |
| PSTN | Same CDC archive; PSTN 1.2, 2007-02-09 |
| BOT | [Mass Storage Bulk-Only Transport 1.0](https://www.usb.org/sites/default/files/usbmassbulk_10.pdf) |
| SCSI | [SPC-3 rev23](https://www.13thmonkey.org/documentation/SCSI/spc3r23.pdf), T10/1416-D, 2005-05-04; [SBC-2 rev16](https://github.com/carmark/papers/blob/498e5e319700ac6a00a6324153cef66b68f69d73/storage/scsi/sbc2r16.pdf), T10/1417-D, 2004-11-13 |
| L612 | [Linux v6.12](https://github.com/torvalds/linux/tree/v6.12), commit `adc218676eef25575469234709c2d87185ca223a` |
| WIN | Microsoft WinUSB API and deployment sources in [WIN-01–WIN-03](#windows-native-requirements) |
| MAC | Official IOUSBHost and entitlement sources in [MAC-01–MAC-03](#macos-native-requirements) |
| CAP | Official [Cynthion analyzer](https://github.com/greatscottgadgets/cynthion/blob/31929c20e81ad2d0726999756102f32bbf83172a/docs/source/getting_started_packetry.rst) and [Packetry instructions](https://github.com/greatscottgadgets/packetry/blob/f63dc4a893e9f33649372229d36c8297e6c004d5/docs/source/quick_start.rst) |

Use the cited specifications for command fields, not T10 catalog entries.
Keep source URLs and hashes, not copies of the standards. Do not submit private information or bypass access controls.

### Retained source retrieval hashes

| File | SHA256 |
| --- | --- |
| U2 archive | `5fe9c53c04033818af396e8852b3acbca5c3a76ba92fab549fd81cd0ea7b3692` |
| U2 base PDF | `d39698a33486c399124af92bd02e4f978fd9a836b5cf4e52e6e4633eb1d89f61` |
| IAD ECN | `494239252b46aed214ef4a22828c0a623b0ec0dac812ef249dc49a1d995c08a7` |
| Unicode ECN | `5964609e49fbd08d25deeceafdf4fe1e1cc0c6699493df3691e780010c73f7c1` |
| CDC archive | `25dd732ab7cec565b18ddb171622c56ce983f73552cde94c2201988d7b0aebcd` |
| Consolidated CDC PDF | `fab226276df40c55019381ab5d58c59e800fe3c4452edfed4f0c9fbdf7d4d1fd` |
| PSTN PDF | `61dff30af2c90d53e53b7de0fc8dc8b6e22f4128442f35abc341a434d49dae19` |
| HID PDF | `206272dacaf01ff34beda038b8ed59abbb02f028394896345c393bc026795d36` |
| BOT PDF | `9137e8eefaf366ba32c7f081719a75a403c48004d47f4252ec36d711dda84a23` |
| SPC-3 rev23 PDF | `cf959ee5b5f80a857134e067a1bab36d03da8dba2d23d0ae429c972cca8adf5c` |
| SBC-2 rev16 PDF | `039afabb272d188c52bf871c79efc958a4c7cf50803fe9a1a86b6c381faa65f1` |
| Linux v6.12 f_fs.c | `42dd5eb95e78fe0161b028ad3f0dd8ed10a60966a06e7d8e63d59ad633cfea43` |

## USB protocol

Apply the listed errata and ECNs. The packet limits below apply to USB 2.0, not eUSB2, HSIC or ICUSB.

### Control transfers

| ID | Exact source | Requirement |
| --- | --- | --- |
| USB-01 | U2 §9.3, Table 9-2 | Decode the eight SETUP bytes in little-endian order. |
| USB-02 | U2 §§5.5.3, 8.5.3 | SETUP precedes Data. Status uses DATA1 in the opposite direction. Limit IN to `wLength`. End a shorter reply with a zero-length packet if it ends on a maximum-packet boundary. Never append one after `wLength` bytes. |
| USB-03 | U2 §§5.5.5, 8.3.1, 9.2.7 | Replacement SETUP aborts unfinished control work; reject stale completions and clear protocol STALL on a new SETUP. |
| USB-04 | U2 §9.2.6 | Complete actions, including OUT processing, before successful Status except where the request specifies otherwise. Queuing Status is not success. A failed Status does not undo an applied action. |
| USB-05 | U2 §§9.2.6.3, 9.4.6 | Send SET_ADDRESS Status at the old address. Change the address after success and allow [address recovery](#control-timing). |
| USB-06 | U2 §§9.2.6.2–9.2.6.5 | Enforce device-processing limits, exclude host-owned gaps, and preserve reset/resume recovery accounting. |
| USB-07 | U2 §9.4, Table 9-3 | Validate recipient, state, value, index, direction and length. With `wLength=0`, ignore bit 7 of `bmRequestType`, omit Data and use IN Status (§9.3.1). |

### Descriptors and endpoint state

| ID | Exact source | Requirement |
| --- | --- | --- |
| USB-08 | U2 §§9.4.7, 9.4.10, 9.6.3–9.6.5 | Keep configuration descriptor index separate from configuration value and interface number separate from alternate value. Configuration selection resets all selected-configuration endpoints; interface selection resets only that interface. Preserve unaffected leases, HALT, and toggles. |
| USB-09 | U2 §§9.4.1, 9.4.5, 9.4.9 | Read actual status; clear HALT with actual data-toggle restart; enforce feature and SYNCH_FRAME support. |
| USB-10 | U2 §§9.4.3, 9.6.1–9.6.6; U2-E | Enforce EP0 sizes, qualifiers, other-speed images, and bounded descriptor replies. |
| USB-11 | U2 §9.6.7; U2-STR | Support LANGID discovery and UTF-16LE strings, including surrogate validation. |
| USB-12 | U2-IAD; CDC §3.2 | Place IAD before its contiguous interfaces and resolve class references to actual interfaces. |

### Periodic service and packet outcomes

| ID | Exact source | Requirement |
| --- | --- | --- |
| USB-13 | U2 §§5.6.3, 5.7.3 | Alternate zero has no nonzero isochronous bandwidth; HS interrupt alternate-zero payload is at most 64 bytes. |
| USB-14 | U2 §9.6.6, Tables 9-13/9-14 | Validate HS periodic payload, transaction count, reserved bits, and interval. |
| USB-15 | U2 §§5.6.4–5.7.4 | Respect 90% FS/LS and 80% HS periodic budgets, including overhead. |
| USB-16 | U2 §§5.6, 5.8 | Preserve packet outcomes; do not retry isochronous packets or promise bulk latency. |
| USB-21 | U2-E | Preserve HS PING outcomes; do not treat bulk/control OUT NAK-rate interval as periodic service. |

### Topology and power

| ID | Exact source | Requirement |
| --- | --- | --- |
| USB-17 | U2 §§4.8.2.1, 5.10, 11.14, 11.18–11.24 | Preserve OS topology and supported FS/LS traffic through HS hubs and transaction translators. |
| USB-18 | U2 §§7.1.7.5, 10.2.8.1 | Opening a session must not reset the device. |
| USB-19 | U2 §§9.1, 9.2, 11.24 | Preserve lifecycle identity through removal, address/path reuse, and topology changes. |
| USB-20 | U2 §§7.1.7.7, 9.2.5; U2-PWR | Suspend preserves state. Wakeup requires authorization and valid native support. |

### Control timing

U2 §9.2.6 sets these limits. Apply exceptions specified by the device class.

| Operation | Limit or recovery |
| --- | --- |
| Reset/resume recovery | 10 ms |
| SET_ADDRESS and no-data standard processing/Status readiness | 50 ms |
| IN first and subsequent packet processing | 500 ms each |
| IN final Status readiness | 50 ms |
| OUT data plus final Status processing | 5 s, excluding allowed host gaps |
| Address recovery after successful Status | 2 ms |
| TEST_MODE entry after Status | At most 3 ms; physical support required |

Exclude time spent waiting for the host. Resume recovery preserves the remaining processing budget.
Count overlapping recovery periods once.

## USB packet limits

Packet payload limits are not aggregate transfer-length limits. Native storage and scheduling may impose additional restrictions.

| Transfer | Low Speed | Full Speed | High Speed | Source |
| --- | --- | --- | --- | --- |
| Control | 8 bytes | 8/16/32/64 bytes | 64 bytes | U2 §5.5.3 |
| Bulk | Unavailable | 8/16/32/64 bytes | 512 bytes | U2 §5.8.3 |
| Interrupt | Up to 8 bytes; interval 10–255 ms | Up to 64 bytes; interval 1–255 ms | Up to 1024 bytes/transaction; encoded interval 1–16 | U2 §§5.7.3–5.7.4, 9.6.6 |
| Isochronous | Unavailable | Up to 1023 bytes; encoded interval 1–16 | Up to 1024 bytes/transaction; encoded interval 1–16 | U2 §§5.6.3–5.6.4, 9.6.6 |

HS intervals encode powers of two microframes. FS isochronous intervals encode powers of two frames.
HS high-bandwidth endpoints require interval one. Two transactions require 513–1024 bytes per transaction; three require 683–1024.
Reject the reserved multiplier and reserved packet-size bits.

## Class requirements

| ID | Exact source | Requirement |
| --- | --- | --- |
| HID-01 | HID §§6.2.1–6.2.2, 7.1.1 | Validate descriptor structure, report IDs, item boundaries and report lengths. |
| HID-02 | HID §§7.2.1–7.2.6, Appendix B | Enforce report format, idle scheduling, protocol selection and boot layouts. |
| CDC-01 | CDC §§3.2, 5.2.3; PSTN §§3.2.2, 5.3 | Header/Union/Call Management/ACM references and capability bits must match actual interfaces, consumers, and notifications. |
| CDC-02 | PSTN §§6.3.10–6.3.13, Tables 17–18 | Line coding is seven bytes; validate control-line state and declared break support. |
| CDC-03 | PSTN §§6.4.2, 6.5.4 | SERIAL_STATE is ten bytes, with the actual logical communication interface and valid notification bits. |
| BOT-01 | BOT §§3.1–3.2 | Implement GET_MAX_LUN and transport reset. Class reset does not clear endpoint HALT or toggle; bus reset is separate. |
| BOT-02 | BOT §§5.1–5.3, 6.2–6.3 | Enforce exact CBW/CSW sizes, signatures, tags, CDB length, residue, and status. |
| BOT-03 | BOT §§5.3.4, 6.6–6.7, Table 6.1 | Enforce the thirteen device/host direction-length cases and Reset/Clear-IN/Clear-OUT recovery. |
| SCSI-01 | SPC-3 §5.2.1, §§6.4, 6.9, 6.21, 6.27, 6.33, §7.6, Annex D; SBC-2 §§5.6, 5.10, 5.18, 5.25 | Apply command, VPD, sense, capacity, write protection, media and range rules to the [command subset](CONTRACTS.md#scsi-command-and-media-safety). |

## Native requirements and checks

### Linux usbfs requirements

Baseline: L612 [usbdevice_fs.h UAPI](https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/usbdevice_fs.h) and [devio.c](https://github.com/torvalds/linux/blob/v6.12/drivers/usb/core/devio.c).

| ID | Exact source locator | Required check |
| --- | --- | --- |
| LNX-01 | L612 devio.c: `proc_do_submiturb`, `async_completed`, `processcompl` | Check acceptance, terminal reap, actual bytes, packet results, and distinct ioctl/transfer errors. |
| LNX-02 | Same: `proc_unlinkurb` | Preserve original URB pointer; check discard/completion race and reap before handback. |
| LNX-03 | Same: `proc_reapurb`, ioctl/poll paths | Drain after removal; distinguish EAGAIN/ENODEV; retain outcomes before close. |
| LNX-04 | Same: `copy_urb_data_to_user`, `find_memory_area` | Check stable record/destination addresses, copyback, and mmap lifetime. |
| LNX-05 | Same: claim/config/interface and bulk-cancel paths | Check explicit claims, native authority, interface effects, and sibling cancellation. |

Check pointer size, alignment, packet arrays and ioctl encoding against native headers on each architecture.
For service and power, see [PM ioctls](https://github.com/torvalds/linux/blob/v6.12/drivers/usb/core/devio.c#L2551-L2589), [ISO errors](https://github.com/torvalds/linux/blob/v6.12/Documentation/driver-api/usb/error-codes.rst) and [xHCI skip causes](https://github.com/torvalds/linux/blob/v6.12/drivers/usb/host/xhci-ring.c#L2739-L2756).

### Linux FunctionFS and configfs requirements

Baseline: L612 [composite.c](https://github.com/torvalds/linux/blob/v6.12/drivers/usb/gadget/composite.c), [f_fs.c](https://github.com/torvalds/linux/blob/v6.12/drivers/usb/gadget/function/f_fs.c), [FunctionFS UAPI](https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/usb/functionfs.h), [FunctionFS instructions](https://github.com/torvalds/linux/blob/v6.12/Documentation/usb/functionfs.rst), and [configfs instructions](https://github.com/torvalds/linux/blob/v6.12/Documentation/usb/gadget_configfs.rst).

| ID | Exact source locator | Required check |
| --- | --- | --- |
| FFS-01 | composite.c; f_fs.c | Device-wide standard requests remain kernel-owned; delegated function setup uses native events. |
| FFS-02 | f_fs.c: EP0 read/write, `__ffs_ep0_stall` | Check correct IN/OUT/no-data/rejection operations; preserve EIDRM and EINTR behavior. |
| FFS-03 | f_fs.c mappings; FunctionFS UAPI | Refresh logical/native interface, string, and endpoint IDs across bind/enable generations. |
| FFS-04 | f_fs.c: `ffs_func_set_alt` | Check alternate settings against the [admission rules](CONTRACTS.md#descriptor-admission) before binding. |
| FFS-05 | f_fs.c: `ffs_func_setup`, `__ffs_ep0_queue_wait`, `ffs_ep0_read` | Check that userspace does not report a STALL after the kernel has returned the OUT payload. |
| FFS-06 | f_fs.c: `ffs_user_copy_worker`, `ffs_aio_cancel`; [AIO UAPI](https://github.com/torvalds/linux/blob/v6.12/include/uapi/linux/aio_abi.h) | Check stable native records, copyback before retirement, cancellation races, eventfd wakeups, and drain before release. |
| FFS-07 | [configfs.c](https://github.com/torvalds/linux/blob/v6.12/drivers/usb/gadget/configfs.c): default groups, `config_desc_make`, `gadget_dev_desc_UDC_store`; configfs instructions | Check explicit stages, configuration suffix/store operations, owned mounts/members, and no unrelated controller teardown. |
| FFS-08 | L612 f_fs.c `ffs_do_single_desc` lines 2516–2606, interface relocation 3369–3377 | 0x24 is unsupported; IAD marks iFunction as STRING but not bFirstInterface as INTERFACE. Reject CDC/IAD profile admission; valid portable descriptor test returns Unsupported, not Malformed. |

### Windows native requirements

Sources: [WinUSB Initialize](https://learn.microsoft.com/en-us/windows/win32/api/winusb/nf-winusb-winusb_initialize), [configuration restriction](https://learn.microsoft.com/en-us/windows-hardware/drivers/wdf/usb-specific-umdf-1-x-interfaces), [AbortPipe](https://learn.microsoft.com/en-us/windows/win32/api/winusb/nf-winusb-winusb_abortpipe), [GetOverlappedResult](https://learn.microsoft.com/en-us/windows/win32/api/winusb/nf-winusb-winusb_getoverlappedresult), [QueryInterfaceSettings](https://learn.microsoft.com/en-us/windows/win32/api/winusb/nf-winusb-winusb_queryinterfacesettings), [pinned usbioctl.h](https://github.com/microsoft/win32metadata/blob/8de8a7b9f47e1bb99550242690ca63c98dfb8fbf/generation/WinSDK/RecompiledIdlHeaders/shared/usbioctl.h), [ISO transfer requirements](https://learn.microsoft.com/en-us/windows-hardware/drivers/usbcon/transfer-data-to-isochronous-endpoints), [ReadIsochPipeAsap](https://learn.microsoft.com/en-us/windows/win32/api/winusb/nf-winusb-winusb_readisochpipeasap), and [WriteIsochPipeAsap](https://learn.microsoft.com/en-us/windows/win32/api/winusb/nf-winusb-winusb_writeisochpipeasap).

| ID | Required check |
| --- | --- |
| WIN-01 | Check overlapped open, default/associated interfaces, first-configuration restriction, and actual pipes. Alternate-setting API values are ordinals, not USB descriptor values. Decode packed hub connection records using pinned native byte offsets, not ordinary Go struct alignment. |
| WIN-02 | Check pipe-wide abort effects, distinct native records/events, and terminal observation before release. |
| WIN-03 | Check registered buffers, packet outcomes, API availability, `ContinueStream` gaps and the [device power policy](https://learn.microsoft.com/en-us/windows/win32/api/winusb/nf-winusb-winusb_setpowerpolicy). |

### macOS native requirements

Sources: [IOUSBHost](https://developer.apple.com/documentation/iousbhost), [pipe enqueue](https://developer.apple.com/documentation/iousbhost/iousbhostpipe/enqueueiorequest(with:length:completionhandler:)), [abort](https://developer.apple.com/documentation/iousbhost/iousbhostpipe/abort(with:error:)), [ioData](https://developer.apple.com/documentation/iousbhost/iousbhostobject/iodata(withcapacity:)), [USB entitlement](https://developer.apple.com/documentation/bundleresources/entitlements/com.apple.security.device.usb), [native frame](https://developer.apple.com/documentation/iousbhost/iousbhostobject/framenumberwithtime%3A), and [interface idle timeout](https://developer.apple.com/documentation/iousbhost/iousbhostinterface/idletimeout).

| ID | Required check |
| --- | --- |
| MAC-01 | Check accepted enqueue/callback drain and rejected enqueue without promised callback. |
| MAC-02 | Check pipe-wide synchronous abort effects without blocking required callback queues. |
| MAC-03 | Check retained fixed-capacity native data, actual SDK ABI, sandbox/access behavior, native frame semantics, and interface idle-policy scope. |

### Capture requirements

| ID | Exact source | Required check |
| --- | --- | --- |
| CAP-01 | CAP; installed packetry-cli help | Record actual analyzer/tool versions and use only commands provided by that version. |
| CAP-02 | CAP connection and capture instructions | Start capture before enumeration; retain capture/hash, loss report, and independent/native logs. |

See [required observations](PLATFORMS.md#required-observations) for the capture checklist.
