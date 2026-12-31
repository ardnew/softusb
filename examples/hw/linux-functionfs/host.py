#!/usr/bin/env python3
"""Check the selected SoftUSB FunctionFS vendor bulk function."""

import argparse


def require_profile(config):
    if config.bConfigurationValue != 1 or config.bNumInterfaces != 1:
        raise RuntimeError("Use only the dedicated single-interface test gadget.")
    interfaces = iter(config)
    interface = next(interfaces, None)
    if (interface is None or next(interfaces, None) is not None or
            interface.bInterfaceNumber != 0 or interface.bAlternateSetting != 0):
        raise RuntimeError("Use only interface zero without alternate settings.")
    endpoints = sorted(interface, key=lambda endpoint: endpoint.bEndpointAddress)
    if (interface.bInterfaceClass != 0xFF or interface.bNumEndpoints != 2 or
            len(endpoints) != 2):
        raise RuntimeError("The selected device does not match the vendor bulk profile.")
    out_address, in_address = (endpoint.bEndpointAddress for endpoint in endpoints)
    if not (1 <= out_address <= 0x0F and 0x81 <= in_address <= 0x8F):
        raise RuntimeError("The selected device does not match the vendor bulk profile.")
    for endpoint in endpoints:
        if endpoint.bmAttributes != 2 or endpoint.wMaxPacketSize != 64:
            raise RuntimeError("Use the Full Speed bulk test profile.")
    return out_address, in_address


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bus", type=int, required=True)
    parser.add_argument("--address", type=int, required=True)
    parser.add_argument("--vendor", type=lambda value: int(value, 16), required=True)
    parser.add_argument("--product", type=lambda value: int(value, 16), required=True)
    args = parser.parse_args()
    if not (1 <= args.bus <= 65535 and 1 <= args.address <= 127 and
            1 <= args.vendor <= 65535 and 1 <= args.product <= 65535):
        parser.error("Enter valid bus, address, vendor, and product values.")

    import usb.core
    import usb.util

    device = usb.core.find(idVendor=args.vendor, idProduct=args.product,
                           bus=args.bus, address=args.address)
    if device is None:
        raise RuntimeError("The selected test device is not present.")
    claimed = False
    try:
        out_address, in_address = require_profile(device.get_active_configuration())
        usb.util.claim_interface(device, 0)
        claimed = True
        for length in (1, 31, 63, 65, 512):
            payload = bytes(index & 0xFF for index in range(length))
            written = device.write(out_address, payload, timeout=3000)
            received = bytes(device.read(in_address, 512, timeout=3000))
            if written != length or received != payload:
                raise RuntimeError(f"Payload mismatch for length {length}.")
            print(f"Verified native bulk echo: {length} bytes")
    finally:
        try:
            if claimed:
                usb.util.release_interface(device, 0)
        finally:
            usb.util.dispose_resources(device)


if __name__ == "__main__":
    main()
