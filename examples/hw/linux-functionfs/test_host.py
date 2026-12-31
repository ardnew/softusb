import unittest
from types import SimpleNamespace

from host import require_profile


class Interface(list):
    bInterfaceNumber = 0
    bAlternateSetting = 0
    bInterfaceClass = 0xFF
    bNumEndpoints = 2


class Configuration:
    bConfigurationValue = 1
    bNumInterfaces = 1

    def __init__(self, addresses=(0x01, 0x81)):
        self.interface = Interface([
            SimpleNamespace(bEndpointAddress=address, bmAttributes=2, wMaxPacketSize=64)
            for address in addresses
        ])
        self.alternates = []

    def __iter__(self):
        yield self.interface
        yield from self.alternates


class ProfileGateTest(unittest.TestCase):
    def test_functionfs_remapped_endpoints_are_selected_by_direction(self):
        self.assertEqual(require_profile(Configuration((0x85, 0x02))), (0x02, 0x85))

    def test_non_test_profiles_cannot_reach_interface_claim(self):
        cases = (
            lambda c: setattr(c, "bConfigurationValue", 2),
            lambda c: setattr(c, "bNumInterfaces", 2),
            lambda c: c.alternates.append(Interface()),
            lambda c: setattr(c.interface, "bInterfaceNumber", 1),
            lambda c: setattr(c.interface, "bAlternateSetting", 1),
            lambda c: setattr(c.interface, "bInterfaceClass", 3),
            lambda c: setattr(c.interface, "bNumEndpoints", 3),
            lambda c: setattr(c.interface[0], "bEndpointAddress", 0x82),
            lambda c: setattr(c.interface[1], "bEndpointAddress", 0x02),
            lambda c: setattr(c.interface[0], "bEndpointAddress", 0x00),
            lambda c: setattr(c.interface[1], "bEndpointAddress", 0x91),
            lambda c: setattr(c.interface[0], "bmAttributes", 3),
            lambda c: setattr(c.interface[0], "bmAttributes", 0x82),
            lambda c: setattr(c.interface[1], "wMaxPacketSize", 512),
        )
        for change in cases:
            config = Configuration()
            change(config)
            with self.subTest(profile=vars(config)), self.assertRaises(RuntimeError):
                require_profile(config)


if __name__ == "__main__":
    unittest.main()
