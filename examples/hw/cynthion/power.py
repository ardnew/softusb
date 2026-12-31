#!/usr/bin/env python3
"""Read one selected analyzer. Do not change its state."""

import argparse


def require_off(state, control_mask, source_mask):
    if not state & control_mask or state & source_mask:
        raise ValueError("TARGET-A power is not safely off. Stop this test.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("bus", type=int)
    parser.add_argument("address", type=int)
    args = parser.parse_args()
    if not 1 <= args.bus <= 65535 or not 1 <= args.address <= 127:
        parser.error("Enter a valid USB bus and device number.")

    import usb.core
    import usb.util
    from cynthion.gateware.analyzer.top import USBAnalyzerState as State
    from cynthion.gateware.analyzer.top import USBAnalyzerVendorRequests as Request

    device = usb.core.find(
        idVendor=0x1D50, idProduct=0x615B, bus=args.bus, address=args.address
    )
    if device is None:
        raise RuntimeError("The selected Cynthion analyzer is not present.")
    try:
        data = device.ctrl_transfer(0xC0, int(Request.GET_STATE), 0, 0, 1, timeout=1000)
        if len(data) != 1:
            raise RuntimeError("The analyzer returned an invalid state length.")
        state = int(data[0])
        print(f"Analyzer bus={args.bus} address={args.address} state=0x{state:02x}")
        sources = sum(1 << bit for bit in (
            State.VBUS_FROM_TARGET_C, State.VBUS_FROM_CONTROL_HOST, State.VBUS_FROM_AUX
        ))
        require_off(state, 1 << State.POWER_CONTROL_ENABLE, sources)
        print("Power control is enabled. All TARGET-A VBUS sources are off.")
    finally:
        usb.util.dispose_resources(device)


if __name__ == "__main__":
    main()
