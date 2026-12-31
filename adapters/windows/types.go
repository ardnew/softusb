package windows

import (
	"encoding/hex"
	"fmt"
	"strconv"
)

// GUID is a Windows device-interface class identifier.
type GUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// ParseGUID parses the canonical [GUID] form, with optional braces.
func ParseGUID(s string) (GUID, error) {
	var g GUID
	if len(s) == 38 && s[0] == '{' && s[37] == '}' {
		s = s[1:37]
	}
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' ||
		s[23] != '-' {
		return g, fmt.Errorf("invalid GUID %q", s)
	}
	var packed [32]byte
	n := 0
	for i := range s {
		if s[i] == '-' {
			continue
		}
		packed[n] = s[i]
		n++
	}
	var decoded [16]byte
	if _, err := hex.Decode(decoded[:], packed[:]); err != nil {
		return g, fmt.Errorf("invalid GUID %q: %w", s, err)
	}
	g.Data1, _ = parseHex32(s[0:8])
	g.Data2, _ = parseHex16(s[9:13])
	g.Data3, _ = parseHex16(s[14:18])
	for i, pair := range [8]string{s[19:21], s[21:23], s[24:26], s[26:28], s[28:30], s[30:32], s[32:34], s[34:36]} {
		v, _ := strconv.ParseUint(pair, 16, 8)
		g.Data4[i] = byte(v)
	}
	return g, nil
}

func parseHex32(s string) (uint32, error) {
	v, err := strconv.ParseUint(s, 16, 32)
	return uint32(v), err
}

func parseHex16(s string) (uint16, error) {
	v, err := strconv.ParseUint(s, 16, 16)
	return uint16(v), err
}

func (g GUID) String() string {
	return fmt.Sprintf(
		"%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		g.Data1,
		g.Data2,
		g.Data3,
		g.Data4[0],
		g.Data4[1],
		g.Data4[2],
		g.Data4[3],
		g.Data4[4],
		g.Data4[5],
		g.Data4[6],
		g.Data4[7],
	)
}

// Limits bounds per-session request, payload, and packet storage.
type Limits struct {
	Requests      int
	TransferBytes int
	IsoPackets    int
}

// PowerPolicy contains the WinUSB automatic-idle policy values. The suspend
// delay is the minimum idle time in milliseconds before WinUSB may suspend.
type PowerPolicy struct {
	AutoSuspend              bool
	SuspendDelayMilliseconds uint32
}

// Error preserves native Windows or Configuration Manager error codes.
type Error struct {
	Operation string
	Code      uint32
	Layer     string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s error 0x%08x", e.Operation, e.Layer, e.Code)
}
