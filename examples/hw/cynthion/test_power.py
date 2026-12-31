import unittest

from power import require_off


class PowerGateTest(unittest.TestCase):
    def test_default_off_and_capture_do_not_require_power(self):
        for state in (0x80, 0xC6, 0xC7):
            require_off(state, 0x80, 0x38)

    def test_each_supply_and_pass_through_are_rejected(self):
        for state in (0x00, 0x06, 0x08, 0x88, 0x90, 0xA0, 0x8F, 0xFF):
            with self.subTest(state=state), self.assertRaises(ValueError):
                require_off(state, 0x80, 0x38)


if __name__ == "__main__":
    unittest.main()
