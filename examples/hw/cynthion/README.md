# Cynthion capture

## Purpose

Use this guide to record USB 2.0 traffic during an approved hardware test.
Cynthion can record low-speed, full-speed, and high-speed traffic.
It does not record USB SuperSpeed traffic.

The script guides a manual Packetry capture.
It reads analyzer power state before and after capture.
It does not change power, start capture, or control the Packetry window.
The installed Packetry command does not provide a separate headless capture command.

| Technical name | Meaning |
| --- | --- |
| CONTROL | The Cynthion connection to the analysis computer |
| TARGET C | The Cynthion connection to the USB test host |
| TARGET A | The Cynthion connection to the USB test device |
| VBUS | The USB power supply connection |
| PCAPNG | The capture file format that retains packets and bus events |
| SHA256 | The hash used to identify the saved file |
| PyUSB | The Python library used for the state read |

## Equipment

- A Linux analysis computer with Cynthion connected.
- A separate USB test host, when available.
- One approved USB 2.0 test device.
- Suitable USB data cables.
- An active graphical session for Packetry.
- [Go toolchain](../../../go.work), Bash, `lsusb`, `sha256sum` and Packetry.
- A Python environment with Cynthion and PyUSB.
- Permission to read the selected analyzer.

Install tools through their approved distribution channels.
Do not update Cynthion firmware or gateware for this test.
The script downloads Go tool dependencies with `go mod tidy`.
It does not install system packages or change access permissions.

## Connections

```mermaid
flowchart LR
    H[USB test host] --> C[TARGET C]
    C --> A[Cynthion analyzer path]
    A --> T[TARGET A]
    T --> D[Approved test device]
    L[Linux analysis host] --> P[CONTROL]
    A -. Capture data .-> P
```

Use Ethernet or Wi-Fi for SSH access to the test host or device board.
Do not depend on the USB connection under test for SSH access.
A same-host capture can have additional limitations. See [Packetry issue 122](https://github.com/greatscottgadgets/packetry/issues/122).

## Power safety

**WARNING: Packetry can apply a saved power setting when capture starts.**
Before opening Packetry, the script requires these analyzer conditions:

- Power control is enabled.
- The TARGET-C, CONTROL, and AUX supply paths to TARGET A are off.

The helper sends only the analyzer `GET_STATE` request.
It does not claim an interface, write a state register, or detach a driver.
A failed check stops the script.
Use an approved power-control procedure to correct the state before another attempt.
Do not replace the analyzer state with a fixed byte.

**WARNING: Do not connect competing VBUS supplies.**
This guide permits only a separately approved TARGET-C supply path.
It does not permit CONTROL or AUX power.
A Pi 5 or VIM3 can require more power than the test host supplies.
Use a manufacturer-approved power arrangement. Do not improvise a power-cable connection.
For the first capture, a low-power test microcontroller is simpler.

The script cannot restore power automatically.
If the script stops, turn TARGET-A power off through the approved control method.
Verify the hardware state. Do not rely only on the saved GUI setting.

## Procedure

1. Select the exact host, device, and permitted test operations.
2. Keep the target power off.
3. Connect the cables as shown.
4. Open a terminal on the analysis computer.
5. Go to this directory.
6. Run `bash run.bash`.
7. Select the analyzer bus and device numbers from the displayed list.
8. Enter the test host and target descriptions.
9. Confirm the read-only power check.
10. Review the selected target and permitted power source.
11. Confirm the manual capture scope.
12. Open Packetry in a second terminal with the printed command.
13. Select the stated analyzer.
14. Set all target power sources off before capture.
15. Start capture.
16. Verify that TARGET-A power remains off.
17. Enable only the approved TARGET-C supply when the test requires power.
18. Execute the approved test on the test host.
19. Turn TARGET-A power off.
20. Stop capture.
21. Save the capture as PCAPNG.
22. Close Packetry.
23. Return to the script.
24. Confirm the final power and capture states.
25. Enter the absolute path of the saved capture.
26. Record the observed speed, transactions, capture loss, and result.

To select tools outside PATH, set their executable paths before the command:

```sh
PYTHON=/opt/python3/bin/python3 \
PACKETRY=/opt/packetry/bin/packetry-cli \
bash run.bash
```

These paths are examples from the current analysis host.
Use the actual tool paths on another host.
Do not add a `capture` subcommand or run `--test-cynthion`.
The analyzer self-test is not evidence for softusb interoperability.

For an additional state read, use the same selected bus and device numbers:

```sh
"$PYTHON" power.py "$BUS" "$ADDRESS"
```

Set these three variables to the selected values before this command.
The helper fails if a power source is active.
During capture, use it only before the approved power-on step or after power is off.

## Results

The script copies the selected file into a new evidence directory.
It saves a SHA256 hash, tool versions, state reads, target descriptions, and operator observations.
The file marker check does not validate every capture block or prove protocol compliance.

Inspect the capture in Packetry.
For enumeration, identify the device descriptor and the configuration request sequence.
For another test, identify the transactions that correspond to the native program's log.
Record any missing packets or capture loss.
Do not infer successful behavior from an incomplete capture.

Packet capture does not prove native memory safety, OS permissions, or USB electrical compliance.
Pair the capture with the selected test program's output.
Capture files can contain private USB data. Review them before distribution.
The script does not upload files.

## Software checks

This command checks the power-state rejection rules without accessing USB:

```sh
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s . -p 'test_*.py'
```

Source: [Cynthion with Packetry](https://cynthion.readthedocs.io/en/latest/getting_started_packetry.html).
