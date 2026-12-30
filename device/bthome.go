package device

import "encoding/binary"

// Measurement is one typed value from BTHome v2 service data (UUID FCD2).
// Binary values use 1 for asserted, button values are native event codes.
type Measurement struct {
	Kind  string
	Value float64
	Unit  string
}
type Advertisement struct {
	PacketID *byte
	Values   []Measurement
}

var binaryObjects = map[byte]string{
	0x0f: "binary", 0x10: "powerOn", 0x11: "opening", 0x15: "batteryLow", 0x16: "charging",
	0x17: "carbonMonoxide", 0x18: "cold", 0x19: "connected", 0x1a: "opening", 0x1b: "opening",
	0x1c: "gas", 0x1d: "heat", 0x1e: "light", 0x1f: "unlocked", 0x20: "moisture", 0x21: "motion", 0x22: "moving",
	0x23: "presence", 0x24: "plug", 0x25: "presence", 0x26: "problem", 0x27: "running", 0x28: "unsafe",
	0x29: "smoke", 0x2a: "sound", 0x2b: "tamper", 0x2c: "vibration", 0x2d: "opening",
}

// DecodeBTHome takes service data without the UUID. Never skip an unknown
// object by guessing its width, or interpret encrypted bytes as readings.
func DecodeBTHome(b []byte) (Advertisement, error) {
	var a Advertisement
	if len(b) < 3 || len(b) > 255 {
		return a, ErrMalformed
	}
	if b[0]&^byte(4) != 0x40 {
		return a, ErrUnsupported
	}
	for b = b[1:]; len(b) > 0; {
		if len(b) < 2 || len(a.Values) >= 32 {
			return Advertisement{}, ErrMalformed
		}
		id := b[0]
		b = b[1:]
		n := 1
		if id == 2 || id == 3 || id == 0xc || id == 0x12 || id == 0xd || id == 0xe || id == 0x45 {
			n = 2
		}
		if id == 4 || id == 5 || id == 0xb {
			n = 3
		}
		if len(b) < n {
			return Advertisement{}, ErrMalformed
		}
		v := float64(b[0])
		if n >= 2 {
			v = float64(binary.LittleEndian.Uint16(b))
		}
		if n == 3 {
			v += 65536 * float64(b[2])
		}
		var m Measurement
		switch id {
		case 0:
			if a.PacketID != nil {
				return Advertisement{}, ErrMalformed
			}
			p := b[0]
			a.PacketID = &p
			b = b[1:]
			continue
		case 1:
			m = Measurement{"battery", v, "%"}
		case 2:
			m = Measurement{"temperature", float64(int16(v)) / 100, "°C"}
		case 3:
			m = Measurement{"humidity", v / 100, "%"}
		case 4:
			m = Measurement{"pressure", v / 100, "hPa"}
		case 5:
			m = Measurement{"illuminance", v / 100, "lx"}
		case 0xb:
			m = Measurement{"power", v / 100, "W"}
		case 0xc:
			m = Measurement{"voltage", v / 1000, "V"}
		case 0xd, 0xe:
			m = Measurement{map[byte]string{0xd: "pm25", 0xe: "pm10"}[id], v, "µg/m³"}
		case 0x12:
			m = Measurement{"co2", v, "ppm"}
		case 0x2e:
			m = Measurement{"humidity", v, "%"}
		case 0x45:
			m = Measurement{"temperature", float64(int16(v)) / 10, "°C"}
		case 0x3a:
			if v > 6 {
				return Advertisement{}, ErrUnsupported
			}
			m = Measurement{"button", v, ""}
		default:
			kind, ok := binaryObjects[id]
			if !ok {
				return Advertisement{}, ErrUnsupported
			}
			if v > 1 {
				return Advertisement{}, ErrMalformed
			}
			m = Measurement{kind, v, ""}
		}
		if m.Unit == "%" && m.Value > 100 {
			return Advertisement{}, ErrMalformed
		}
		a.Values = append(a.Values, m)
		b = b[n:]
	}
	if len(a.Values) == 0 {
		return Advertisement{}, ErrMalformed
	}
	return a, nil
}
