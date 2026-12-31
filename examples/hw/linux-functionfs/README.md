# Linux FunctionFS vendor bulk test

## Purpose

Use a Linux device board to execute SoftUSB's native FunctionFS function.
Use a separate Linux host to send and receive known data.
This guide checks a Full Speed vendor bulk function.
It does not advertise HID, CDC, or mass storage.

| Technical name | Meaning |
| --- | --- |
| UDC | The Linux USB device controller |
| FunctionFS | The Linux interface for a userspace USB function |
| configfs | The Linux filesystem used to create a USB gadget |
| Gadget | One Linux USB device configuration |
| VID / PID | The USB vendor and product identifiers |
| VBUS | The USB power supply connection |
| Bulk echo | A transfer that returns the received bytes without changes |
| PyUSB / libusb | The independent host library and its native USB backend |

## Equipment and prerequisites

- A dedicated Pi Zero W, Pi 5, or another Linux board with a usable UDC.
- An amd64, arm64, or 32-bit ARM Linux system on the device board.
- An existing configfs mount at `/sys/kernel/config`.
- Kernel support for USB gadgets, configfs, and FunctionFS.
- An unused UDC visible under `/sys/class/udc`.
- A separate Linux USB host with PyUSB, libusb and `lsusb`.
- The [Go version required by the workspace](../../../go.work) or later on both computers.
- Bash and Linux filesystem tools on the board.
- A complete SoftUSB checkout on the board and the independent host.
- Approved VID/PID values and a verified board power arrangement.
- Separate Ethernet or Wi-Fi access to the board.

The Go command in this directory uses the SoftUSB FunctionFS adapter.
Each script downloads its Go dependencies with `go mod tidy`.

The Pi 5 uses its USB-C device-mode connection, not a USB-A host port.
The Zero W uses the micro-USB port labeled **USB**, not **PWR IN**. Both ports share the 5 V rail: use the host as the only supply, or disconnect host VBUS when powering the board separately.
Check the board's installed kernel and device-tree configuration before this test.
Do not use Khadas VIM3 kernel 5.15.137 build 1.7.5 for this procedure: the physical test failed to enumerate a usable configuration and the board rebooted after a kernel panic.
Use the Pi 5 or another controller with a supported kernel.
See the [VIM3 findings](../../../docs/PLATFORMS.md#vim3-functionfs-setup-and-boot-recovery).

Sources: [Pi device-mode ports](https://www.raspberrypi.com/news/usb-gadget-mode-in-raspberry-pi-os-ssh-over-usb/), [VIM3 gadget setup](https://docs.khadas.com/products/sbc/vim3/configurations/usb-gadget).

**WARNING: Do not stop an existing gadget service or unbind another gadget.**
The script refuses a controller with an existing configfs owner.
Request separate approval if a board configuration change is necessary.
The script does not load modules, change device-tree settings, or reboot the board.
Creating a FunctionFS function can cause the kernel to load its module.
The operator must approve that setup separately.

**WARNING: Verify board power before connecting USB.**
A Pi 5 can require more current than a USB 2.0 host supplies.
Use a manufacturer-approved power arrangement. Do not connect competing VBUS supplies.
Select power attributes and maximum VBUS current that match the physical arrangement.
USB 2.0 encodes maximum current in 2 mA units. Enter an even current value.
The guide forces Full Speed. It does not qualify High Speed or USB Power Delivery.

## Connections

```mermaid
flowchart LR
    H[Independent Linux USB host] --> A[Cynthion analyzer path]
    A --> D[Linux board device-mode port]
    D --> F[SoftUSB FunctionFS function]
    C[Linux analysis computer] -. CONTROL .-> A
    N[Ethernet or Wi-Fi] -. SSH .-> D
```

Cynthion is optional. Without it, connect the host directly to the board's device-mode port.
With Cynthion, also use the [capture guide](../cynthion/README.md).
Do not use USB gadget networking for the board's SSH connection.
The bind and unbind operations change that USB connection.

## Three terminals

| Terminal | Location | Purpose |
| --- | --- | --- |
| A | Device board | Run the guide and native function program |
| B | Device board | Review and execute the approved privileged setup and teardown commands |
| C | Independent Linux host | Run the PyUSB bulk client |

The script generates commands. It does not execute privileged setup or teardown commands.
Review each generated file before execution.
Use only the evidence directory printed by the current run.
Do not reuse command files from an earlier run.

## Procedure

### 1. Prepare the selected function

1. Open terminals A and B through the independent network connection.
2. In terminal A, go to this directory.
3. Run `bash run.bash`.
4. Select the unused UDC.
5. Enter a new gadget name.
6. Enter the approved VID/PID values.
7. Enter the approved maximum VBUS current.
8. Select the verified power arrangement.
9. Confirm the power review.
10. Read the environment and descriptor results.
11. In terminal B, enter the printed evidence directory:

```sh
read -r -p 'Evidence directory: ' EVIDENCE
cat "$EVIDENCE/setup.txt"
```

12. Check every selected value in the file.
13. Obtain approval for the stated creation and mount operations.
14. Execute only the reviewed file:

```sh
sudo bash -- "$EVIDENCE/setup.txt"
```

15. If a command fails, stop and use the partial-setup instructions below.
16. In terminal A, confirm successful setup.

The setup creates one new gadget and one new FunctionFS mount.
The mount permits the current operator to access its endpoint files.
It does not grant access to another gadget or device.
The setup does not bind a controller.

### 2. Register descriptors and bind

1. In terminal A, review the selected mount and the registration scope.
2. Confirm registration.
3. Wait for the `registered; bind through the deployment owner` message.
4. In terminal B, read the generated `bind.txt` file.
5. Check the gadget name, controller, and recorded resource identity.
6. Obtain approval to bind only this gadget to that controller.
7. Execute the reviewed file:

```sh
sudo bash -- "$EVIDENCE/bind.txt"
```

8. Check enumeration on the independent host.

The bind commands require registered descriptors and an empty gadget binding.
Kernels without a FunctionFS `ready` attribute enforce registration during the UDC bind; still wait for the registration message before running `bind.txt`.
They refuse an unexpected function, configuration, or symbolic link.
The kernel must reject a controller that another owner acquired.
Do not bypass a failed check.

### 3. Execute the independent transfer test

1. Locate the SoftUSB checkout on the independent Linux host.
2. Open terminal C on that host.
3. Go to the example directory.
4. Run `bash host.bash`.
5. Enter the same VID/PID values.
6. Select the current bus and device numbers.
7. Verify the physical board and its USB port.
8. Confirm the interface claim and the stated transfer sizes.
9. Read the five verified payload results.
10. Retain the host evidence directory.

The client sends 1, 31, 63, 65, and 512 bytes.
It checks the complete returned payload for each transfer.
The client uses the enumerated bulk endpoint addresses, which the UDC may remap.
The client does not reset the device, change configuration, or detach a driver.
A busy interface is a test failure, not permission to remove its owner.

### 4. Unbind and close

1. Keep terminal A running until the host test ends.
2. In terminal B, read `unbind.txt`.
3. Obtain approval to disconnect the selected gadget.
4. Execute the reviewed file:

```sh
sudo bash -- "$EVIDENCE/unbind.txt"
```

5. Wait for the native function program to end in terminal A.
6. In terminal B, read `cleanup.txt`.
7. Confirm the recorded gadget identity and mount ID.
8. Execute the reviewed file:

```sh
sudo bash -- "$EVIDENCE/cleanup.txt"
```

9. In terminal A, confirm successful cleanup.
10. Record the host result, native function result, and capture observations.

Cleanup removes only the selected link, mount, function, and gadget directories.
It does not use recursive removal or a lazy unmount.
A changed identity, mount, binding, or composite member stops teardown.
Do not bypass the check or remove an unrelated resource.

## Cancellation and partial setup

Cancel a script confirmation to stop before the next automated operation.
Generated command files do not execute automatically.
A cancellation after manual setup does not remove the resources.

If setup fails, retain its output and identify the last successful command.
Check that the new gadget is unbound.
Do not remove a resource unless you can prove this run created it.
If a link was not created, do not use a cleanup file that requires that link.
If registration never started, close no function process.
Unmount only the new FunctionFS mount, then remove only the new empty directories.
Never use `rm -rf` to repair a partial setup.

Do not stop a bound function program before unbinding.
If binding fails, keep the program and terminal B available while you examine the native error.
Record all remaining resources if safe teardown cannot finish.
A failed or incomplete teardown is not a qualification pass.

## Evidence and limits

Retain the board log, host log, selected identities, approved operations, and any packet capture.
A successful echo verifies only the tested Full Speed vendor bulk path.
It does not establish HID, CDC, storage, ISO timing, suspend, or Windows/macOS compatibility.
It is not proof of USB electrical compliance.
The independent PyUSB client does not qualify the SoftUSB host adapter.

Logs can contain private device identifiers. Review them before distribution.
Neither script uploads evidence.

## Software checks

This command checks device-profile rejection without accessing USB:

```sh
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s . -p 'test_*.py'
```
