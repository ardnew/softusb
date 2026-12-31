package usb

// PeriodicInterval returns the descriptor-defined service interval in
// microseconds (USB 2.0 table 9-13). It does not promise native scheduling
// support, actual service, or bandwidth admission. Low/full-speed interrupt
// intervals are literal frame counts; full-speed ISO and high-speed periodic
// intervals use exponents, with different frame and microframe durations.
func PeriodicInterval(
	speed Speed,
	transfer TransferType,
	interval uint8,
) (uint32, Code) {
	if transfer != Interrupt && transfer != Isochronous {
		return 0, Unsupported
	}
	switch speed {
	case Low:
		if transfer == Isochronous {
			return 0, Unsupported
		}
		if interval < 10 {
			return 0, Malformed
		}
		return uint32(interval) * 1000, OK
	case Full:
		if transfer == Interrupt {
			if interval == 0 {
				return 0, Malformed
			}
			return uint32(interval) * 1000, OK
		}
		if interval == 0 || interval > 16 {
			return 0, Malformed
		}
		return uint32(1000) << (interval - 1), OK
	case High:
		if interval == 0 || interval > 16 {
			return 0, Malformed
		}
		return uint32(125) << (interval - 1), OK
	default:
		return 0, Unsupported
	}
}
