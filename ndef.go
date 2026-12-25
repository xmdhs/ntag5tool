package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
)

// Type5CC represents an NFC Forum Type 5 Capability Container (4-byte or 8-byte).
type Type5CC struct {
	Magic           byte // 0xE1 (1-byte addr) or 0xE2 (2-byte addr)
	VersionAccess   byte // High nibble: version (0x40 = v1.0), low nibble: R/W access (0x00 = open R/W)
	MLEN            byte // If != 0, 4-byte CC and data area size = MLEN * 8 bytes; if 0, 8-byte CC
	Features        byte // Bit 0: Read Multiple Blocks, Bit 3: Lock Block, Bit 4: Special Frame
	ExtendedMLEN    uint16
	SizeBytes       int // CC size in bytes (4 or 8)
	DataAreaBytes   int // Total data area size indicated by CC
	Valid           bool
}

func ParseType5CC(mem []byte) Type5CC {
	if len(mem) < 4 {
		return Type5CC{}
	}
	cc := Type5CC{
		Magic:         mem[0],
		VersionAccess: mem[1],
		MLEN:          mem[2],
		Features:      mem[3],
	}
	if cc.Magic != 0xE1 && cc.Magic != 0xE2 {
		return cc
	}
	if cc.MLEN != 0 {
		cc.SizeBytes = 4
		cc.DataAreaBytes = int(cc.MLEN) * 8
		cc.Valid = true
		return cc
	}
	if len(mem) >= 8 {
		cc.SizeBytes = 8
		cc.ExtendedMLEN = binary.BigEndian.Uint16(mem[6:8])
		cc.DataAreaBytes = int(cc.ExtendedMLEN) * 8
		cc.Valid = true
	}
	return cc
}

func (c Type5CC) String() string {
	if !c.Valid {
		return fmt.Sprintf("Invalid/Unformatted (Magic=0x%02X)", c.Magic)
	}
	addrMode := "1-byte"
	if c.Magic == 0xE2 {
		addrMode = "2-byte"
	}
	verMaj := (c.VersionAccess >> 6) & 0x03
	verMin := (c.VersionAccess >> 4) & 0x03
	return fmt.Sprintf("Valid %d-byte CC (Magic=0x%02X %s-addr, v%d.%d, Access=0x%X, DataArea=%dB, Features=0x%02X)",
		c.SizeBytes, c.Magic, addrMode, verMaj, verMin, c.VersionAccess&0x0F, c.DataAreaBytes, c.Features)
}

// ExtractNDEFFromType5 parses TLV blocks after the CC and returns the first NDEF Message TLV (0x03) payload.
func ExtractNDEFFromType5(mem []byte) (Type5CC, []byte, error) {
	cc := ParseType5CC(mem)
	if !cc.Valid {
		return cc, nil, fmt.Errorf("no valid Type 5 Capability Container at block 0")
	}
	i := cc.SizeBytes
	for i < len(mem) {
		t := mem[i]
		i++
		switch t {
		case 0x00: // NULL TLV
			continue
		case 0xFE: // Terminator TLV
			return cc, nil, fmt.Errorf("reached Terminator TLV (0xFE) without finding NDEF Message TLV (0x03)")
		default:
			if i >= len(mem) {
				return cc, nil, fmt.Errorf("truncated TLV 0x%02X length", t)
			}
			var length int
			if mem[i] == 0xFF {
				if i+2 >= len(mem) {
					return cc, nil, fmt.Errorf("truncated 3-byte TLV length")
				}
				length = int(binary.BigEndian.Uint16(mem[i+1 : i+3]))
				i += 3
			} else {
				length = int(mem[i])
				i++
			}
			if i+length > len(mem) {
				return cc, nil, fmt.Errorf("TLV 0x%02X payload length %d exceeds buffer (%d remaining)", t, length, len(mem)-i)
			}
			val := mem[i : i+length]
			i += length
			if t == 0x03 {
				return cc, val, nil
			}
		}
	}
	return cc, nil, fmt.Errorf("NDEF Message TLV (0x03) not found")
}

// WrapType5NDEFTLV wraps raw NDEF bytes in a Type 5 TLV (0x03 <len> <ndef> 0xFE) padded to 4-byte block boundary.
func WrapType5NDEFTLV(ndef []byte) []byte {
	var buf bytes.Buffer
	buf.WriteByte(0x03) // NDEF Message TLV
	if len(ndef) < 0xFF {
		buf.WriteByte(byte(len(ndef)))
	} else {
		buf.WriteByte(0xFF)
		buf.WriteByte(byte(len(ndef) >> 8))
		buf.WriteByte(byte(len(ndef) & 0xFF))
	}
	buf.Write(ndef)
	buf.WriteByte(0xFE) // Terminator TLV
	for buf.Len()%BlockSize != 0 {
		buf.WriteByte(0x00)
	}
	return buf.Bytes()
}

// NDEFRecord represents a decoded NDEF record.
type NDEFRecord struct {
	TNF     byte
	Type    []byte
	ID      []byte
	Payload []byte
}

// ParseNDEFMessage parses one or more NDEF records from a raw NDEF message.
func ParseNDEFMessage(msg []byte) ([]NDEFRecord, error) {
	var recs []NDEFRecord
	i := 0
	for i < len(msg) {
		hdr := msg[i]
		i++
		me := (hdr & 0x40) != 0
		sr := (hdr & 0x10) != 0
		il := (hdr & 0x08) != 0
		tnf := hdr & 0x07

		if i >= len(msg) {
			return recs, fmt.Errorf("truncated NDEF type length")
		}
		typeLen := int(msg[i])
		i++

		var payloadLen int
		if sr {
			if i >= len(msg) {
				return recs, fmt.Errorf("truncated NDEF short payload length")
			}
			payloadLen = int(msg[i])
			i++
		} else {
			if i+4 > len(msg) {
				return recs, fmt.Errorf("truncated NDEF payload length")
			}
			payloadLen = int(binary.BigEndian.Uint32(msg[i : i+4]))
			i += 4
		}

		idLen := 0
		if il {
			if i >= len(msg) {
				return recs, fmt.Errorf("truncated NDEF ID length")
			}
			idLen = int(msg[i])
			i++
		}

		if i+typeLen+idLen+payloadLen > len(msg) {
			return recs, fmt.Errorf("truncated NDEF record body (need %d, have %d)", typeLen+idLen+payloadLen, len(msg)-i)
		}

		rec := NDEFRecord{
			TNF:     tnf,
			Type:    append([]byte(nil), msg[i:i+typeLen]...),
			ID:      append([]byte(nil), msg[i+typeLen:i+typeLen+idLen]...),
			Payload: append([]byte(nil), msg[i+typeLen+idLen:i+typeLen+idLen+payloadLen]...),
		}
		i += typeLen + idLen + payloadLen
		recs = append(recs, rec)
		if me {
			break
		}
	}
	return recs, nil
}

var ndefURIPrefixes = []string{
	"",                         // 0x00
	"http://www.",              // 0x01
	"https://www.",             // 0x02
	"http://",                  // 0x03
	"https://",                 // 0x04
	"tel:",                     // 0x05
	"mailto:",                  // 0x06
	"ftp://anonymous:anonymous@", // 0x07
	"ftp://ftp.",               // 0x08
	"ftps://",                  // 0x09
	"sftp://",                  // 0x0A
	"smb://",                   // 0x0B
	"nfs://",                   // 0x0C
	"ftp://",                   // 0x0D
	"dav://",                   // 0x0E
	"news:",                    // 0x0F
	"telnet://",                // 0x10
	"imap:",                    // 0x11
	"rtsp://",                  // 0x12
	"urn:",                     // 0x13
	"pop:",                     // 0x14
	"sip:",                     // 0x15
	"sips:",                    // 0x16
	"tftp:",                    // 0x17
	"btspp://",                 // 0x18
	"btl2cap://",               // 0x19
	"btgoep://",                // 0x1A
	"tcpobex://",               // 0x1B
	"irdaobex://",              // 0x1C
	"file://",                  // 0x1D
	"urn:epc:id:",              // 0x1E
	"urn:epc:tag:",             // 0x1F
	"urn:epc:pat:",             // 0x20
	"urn:epc:raw:",             // 0x21
	"urn:epc:",                 // 0x22
	"urn:nfc:",                 // 0x23
}

// Describe returns a human-readable interpretation of an NDEFRecord.
func (r NDEFRecord) Describe() string {
	tnfNames := map[byte]string{
		0x00: "Empty",
		0x01: "Well-Known",
		0x02: "MIME",
		0x03: "Absolute URI",
		0x04: "External",
		0x05: "Unknown",
		0x06: "Unchanged",
		0x07: "Reserved",
	}
	tnfStr := tnfNames[r.TNF]
	if tnfStr == "" {
		tnfStr = fmt.Sprintf("TNF=0x%X", r.TNF)
	}

	// Well-known URI ("U")
	if r.TNF == 0x01 && string(r.Type) == "U" && len(r.Payload) >= 1 {
		code := int(r.Payload[0])
		prefix := ""
		if code < len(ndefURIPrefixes) {
			prefix = ndefURIPrefixes[code]
		}
		return fmt.Sprintf("[%s Type=U] URI: %s%s", tnfStr, prefix, string(r.Payload[1:]))
	}
	// Well-known Text ("T")
	if r.TNF == 0x01 && string(r.Type) == "T" && len(r.Payload) >= 1 {
		langLen := int(r.Payload[0] & 0x3F)
		if 1+langLen <= len(r.Payload) {
			lang := string(r.Payload[1 : 1+langLen])
			text := string(r.Payload[1+langLen:])
			return fmt.Sprintf("[%s Type=T lang=%s] Text: %q", tnfStr, lang, text)
		}
	}
	return fmt.Sprintf("[%s Type=%q PayloadLen=%d] Payload=% X (%q)", tnfStr, string(r.Type), len(r.Payload), r.Payload, sanitizeASCII(r.Payload))
}

func sanitizeASCII(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		if c >= 32 && c < 127 {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('.')
		}
	}
	return sb.String()
}

// BuildNDEFURI builds a single-record NDEF message for a URI (e.g. "https://example.com").
func BuildNDEFURI(uri string) []byte {
	var code byte = 0x00
	rest := uri
	// Pick longest matching prefix
	bestLen := 0
	for i := 1; i < len(ndefURIPrefixes); i++ {
		p := ndefURIPrefixes[i]
		if strings.HasPrefix(uri, p) && len(p) > bestLen {
			code = byte(i)
			rest = uri[len(p):]
			bestLen = len(p)
		}
	}
	payload := append([]byte{code}, []byte(rest)...)
	return buildSingleNDEFRecord(0x01, []byte("U"), payload)
}

// BuildNDEFText builds a single-record NDEF UTF-8 Text message.
func BuildNDEFText(text, lang string) []byte {
	if lang == "" {
		lang = "en"
	}
	if len(lang) > 63 {
		lang = lang[:63]
	}
	payload := make([]byte, 0, 1+len(lang)+len(text))
	payload = append(payload, byte(len(lang)&0x3F)) // UTF-8 (bit 7 = 0)
	payload = append(payload, []byte(lang)...)
	payload = append(payload, []byte(text)...)
	return buildSingleNDEFRecord(0x01, []byte("T"), payload)
}

func buildSingleNDEFRecord(tnf byte, recType, payload []byte) []byte {
	var buf bytes.Buffer
	hdr := byte(0x80 | 0x40 | (tnf & 0x07)) // MB=1, ME=1
	if len(payload) < 256 {
		hdr |= 0x10 // SR=1
	}
	buf.WriteByte(hdr)
	buf.WriteByte(byte(len(recType)))
	if len(payload) < 256 {
		buf.WriteByte(byte(len(payload)))
	} else {
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(payload)))
		buf.Write(l[:])
	}
	buf.Write(recType)
	buf.Write(payload)
	return buf.Bytes()
}
