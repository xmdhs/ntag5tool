package main

import (
	"bytes"
	"reflect"
	"testing"
)

type mockTransport struct {
	lastWRTx  []byte
	wrResp    []byte
	writes    [][]byte
	gpioCalls []uint8
}

func (m *mockTransport) WriteRead(tx []byte, rxLen int) ([]byte, error) {
	m.lastWRTx = append([]byte(nil), tx...)
	if len(m.wrResp) >= rxLen {
		return m.wrResp[:rxLen], nil
	}
	return make([]byte, rxLen), nil
}

func (m *mockTransport) Write(data []byte) (int, error) {
	m.writes = append(m.writes, append([]byte(nil), data...))
	return len(data), nil
}

func (m *mockTransport) Read(rxLen int) ([]byte, error) {
	return make([]byte, rxLen), nil
}

func (m *mockTransport) SetGPIO(level uint8) error {
	m.gpioCalls = append(m.gpioCalls, level)
	return nil
}

func TestNTAG5WireFormats(t *testing.T) {
	mt := &mockTransport{wrResp: []byte{0x54, 0x00, 0x09, 0x02}}
	tag := NewNTAG5(mt)

	// READ MEMORY: 2-byte big-endian block address
	got, err := tag.ReadBlocks(0x103E, 1)
	if err != nil {
		t.Fatalf("ReadBlocks error: %v", err)
	}
	if !bytes.Equal(mt.lastWRTx, []byte{0x10, 0x3E}) {
		t.Fatalf("ReadBlocks TX = %X, want 103E", mt.lastWRTx)
	}
	if !bytes.Equal(got, []byte{0x54, 0x00, 0x09, 0x02}) {
		t.Fatalf("ReadBlocks RX = %X", got)
	}

	// READ SESSION REGISTER: 3-byte address [MEMA_H, MEMA_L, REGA] -> 1 byte
	mt.wrResp = []byte{0x83}
	reg, err := tag.ReadSessionReg(RegStatus, 1)
	if err != nil {
		t.Fatalf("ReadSessionReg error: %v", err)
	}
	if !bytes.Equal(mt.lastWRTx, []byte{0x10, 0xA0, 0x01}) {
		t.Fatalf("ReadSessionReg TX = %X, want 10A001", mt.lastWRTx)
	}
	if reg != 0x83 {
		t.Fatalf("ReadSessionReg got 0x%02X, want 0x83", reg)
	}

	// WRITE SESSION REGISTER: 5-byte [MEMA_H, MEMA_L, REGA, MASK, VAL]
	if err := tag.WriteSessionReg(RegEDConfig, 0, 0x0F, 0x01); err != nil {
		t.Fatalf("WriteSessionReg error: %v", err)
	}
	wantWrite := []byte{0x10, 0xA8, 0x00, 0x0F, 0x01}
	if len(mt.writes) != 1 || !bytes.Equal(mt.writes[0], wantWrite) {
		t.Fatalf("WriteSessionReg TX = %X, want %X", mt.writes, wantWrite)
	}

	// WRITE SRAM: multi-block without EEPROM wait
	mt.writes = nil
	sramPayload := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	if err := tag.WriteBlocks(SRAMStartBlock, sramPayload); err != nil {
		t.Fatalf("WriteBlocks SRAM error: %v", err)
	}
	wantSRAM := append([]byte{0x20, 0x00}, sramPayload...)
	if len(mt.writes) != 1 || !bytes.Equal(mt.writes[0], wantSRAM) {
		t.Fatalf("SRAM Write TX = %X, want %X", mt.writes, wantSRAM)
	}
}

func TestNDEFEncodeDecodeRoundTrip(t *testing.T) {
	uri := "https://www.mi.com/redmibook"
	ndef := BuildNDEFURI(uri)
	tlv := WrapType5NDEFTLV(ndef)
	mem := append([]byte{0xE1, 0x40, 0x7F, 0x01}, tlv...)

	cc, extracted, err := ExtractNDEFFromType5(mem)
	if err != nil {
		t.Fatalf("ExtractNDEFFromType5 error: %v", err)
	}
	if !cc.Valid || cc.SizeBytes != 4 || cc.DataAreaBytes != 0x7F*8 {
		t.Fatalf("unexpected CC: %+v", cc)
	}
	if !bytes.Equal(extracted, ndef) {
		t.Fatalf("extracted NDEF mismatch")
	}
	recs, err := ParseNDEFMessage(extracted)
	if err != nil || len(recs) != 1 {
		t.Fatalf("ParseNDEFMessage err=%v recs=%v", err, recs)
	}
	wantDesc := "[Well-Known Type=U] URI: https://www.mi.com/redmibook"
	if got := recs[0].Describe(); got != wantDesc {
		t.Fatalf("URI Describe = %q, want %q", got, wantDesc)
	}

	textNDEF := BuildNDEFText("Hello NTAG5!", "en")
	textRecs, err := ParseNDEFMessage(textNDEF)
	if err != nil || len(textRecs) != 1 {
		t.Fatalf("ParseNDEFMessage text err=%v", err)
	}
	if !reflect.DeepEqual(string(textRecs[0].Type), "T") {
		t.Fatalf("unexpected type: %q", textRecs[0].Type)
	}
	if got := textRecs[0].Describe(); got != `[Well-Known Type=T lang=en] Text: "Hello NTAG5!"` {
		t.Fatalf("Text Describe = %q", got)
	}
}
