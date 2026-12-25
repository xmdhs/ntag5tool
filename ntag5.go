package main

import (
	"fmt"
	"strings"
	"time"
)

const (
	BlockSize = 4

	// Memory map (I2C perspective, 16-bit block addresses, 4 bytes per block)
	UserMemStartBlock uint16 = 0x0000
	UserMemEndBlock   uint16 = 0x01FF // 512 blocks = 2048 bytes (NTP5332 / NTA5332)
	UserMemTotalBytes        = 2048

	ConfigMemStartBlock uint16 = 0x1000
	ConfigMemEndBlock   uint16 = 0x1041

	SRAMStartBlock uint16 = 0x2000
	SRAMEndBlock   uint16 = 0x203F // 64 blocks = 256 bytes
	SRAMTotalBytes        = 256

	// Key Configuration EEPROM blocks (require POR / soft-reset to take effect)
	CfgOrigSigStart    uint16 = 0x1000 // 0x1000..0x1007 (32B ECC originality signature)
	CfgHeader          uint16 = 0x1008 // Byte 0: Configuration Header (CH)
	CfgCustomerID      uint16 = 0x1009 // Byte 0: Customer ID (CID)
	CfgNFCGlobalCrypto uint16 = 0x100C // NFC Global Crypto Header
	CfgConfig          uint16 = 0x1037 // CONFIG_0, CONFIG_1, CONFIG_2
	CfgSyncDataBlock   uint16 = 0x1038 // SYNC_DATA_BLOCK
	CfgPWMGPIO         uint16 = 0x1039 // PWM_GPIO_CONFIG
	CfgPWM0            uint16 = 0x103A // PWM0_ON_OFF
	CfgPWM1            uint16 = 0x103B // PWM1_ON_OFF
	CfgWDT             uint16 = 0x103C // WDT_CONFIG
	CfgEHED            uint16 = 0x103D // EH_CONFIG & ED_CONFIG
	CfgI2CTarget       uint16 = 0x103E // Byte 0: I2C_TARGET_ADDR (default 0x54)
	CfgSecConf         uint16 = 0x103F // DEV_SEC_CONFIG / SEC_CONF
	CfgALMConf         uint16 = 0x1040 // Active Load Modulation (NTA5332)

	// Session Registers (I2C perspective, volatile, immediate effect)
	// Accessed via READ REGISTER (3B TX -> 1B RX) / WRITE REGISTER (5B TX with mask)
	RegStatus          uint16 = 0x10A0 // Byte 0: STATUS0, Byte 1: STATUS1
	RegConfig          uint16 = 0x10A1 // Byte 0: CONFIG_0, Byte 1: CONFIG_1, Byte 2: CONFIG_2
	RegSyncDataBlock   uint16 = 0x10A2
	RegPWMGPIOConfig   uint16 = 0x10A3
	RegPWM0OnOff       uint16 = 0x10A4
	RegPWM1OnOff       uint16 = 0x10A5
	RegWDTConfig       uint16 = 0x10A6
	RegEHConfig        uint16 = 0x10A7
	RegEDConfig        uint16 = 0x10A8
	RegI2CTargetConfig uint16 = 0x10A9
	RegResetGen        uint16 = 0x10AA
	RegEDIntrClear     uint16 = 0x10AB
	RegI2CMConfig      uint16 = 0x10AC
	RegI2CMStatus      uint16 = 0x10AD
)

// Transport abstracts low-level SPB I2C operations so protocol logic stays clean.
type Transport interface {
	WriteRead(writeData []byte, readLen int) ([]byte, error)
	Write(data []byte) (int, error)
	Read(readLen int) ([]byte, error)
	SetGPIO(level uint8) error
}

// NTAG5 implements the NXP NTP5332 / NTA5332 I2C slave protocol.
type NTAG5 struct {
	tr Transport
}

func NewNTAG5(tr Transport) *NTAG5 {
	return &NTAG5{tr: tr}
}

// ReadBlocks reads count consecutive 4-byte blocks starting at startBlock via I2C READ MEMORY.
// Wire format: [BL_AD1, BL_AD0] -> Repeated START -> [4 * count bytes]
func (n *NTAG5) ReadBlocks(startBlock uint16, count int) ([]byte, error) {
	if count <= 0 {
		return nil, fmt.Errorf("count must be > 0")
	}
	const maxChunkBlocks = 16 // 64 bytes per I2C transaction to avoid SPB buffer limits
	out := make([]byte, 0, count*BlockSize)
	remaining := count
	curBlock := startBlock

	for remaining > 0 {
		chunk := remaining
		if chunk > maxChunkBlocks {
			chunk = maxChunkBlocks
		}
		addr := []byte{byte(curBlock >> 8), byte(curBlock & 0xFF)}
		data, err := n.tr.WriteRead(addr, chunk*BlockSize)
		if err != nil {
			return nil, fmt.Errorf("ReadBlocks(0x%04X, %d) failed: %w", curBlock, chunk, err)
		}
		if len(data) != chunk*BlockSize {
			return nil, fmt.Errorf("ReadBlocks(0x%04X, %d) short read: got %d bytes, want %d", curBlock, chunk, len(data), chunk*BlockSize)
		}
		out = append(out, data...)
		curBlock += uint16(chunk)
		remaining -= chunk
	}
	return out, nil
}

// WriteBlock writes a single 4-byte block via I2C WRITE MEMORY.
// Wire format: [BL_AD1, BL_AD0, D0, D1, D2, D3]
func (n *NTAG5) WriteBlock(blockAddr uint16, data [BlockSize]byte) error {
	frame := []byte{
		byte(blockAddr >> 8),
		byte(blockAddr & 0xFF),
		data[0], data[1], data[2], data[3],
	}
	written, err := n.tr.Write(frame)
	if err != nil {
		return fmt.Errorf("WriteBlock(0x%04X) failed: %w", blockAddr, err)
	}
	if written != len(frame) {
		return fmt.Errorf("WriteBlock(0x%04X) short write: %d/%d bytes", blockAddr, written, len(frame))
	}

	// Non-SRAM addresses are EEPROM and require a ~4-5ms programming cycle.
	if !IsSRAMBlock(blockAddr) {
		if err := n.WaitEEPROMReady(50 * time.Millisecond); err != nil {
			return fmt.Errorf("WriteBlock(0x%04X) wait EEPROM: %w", blockAddr, err)
		}
	}
	return nil
}

// WriteBlocks writes a slice of bytes (length must be a multiple of 4) starting at startBlock.
func (n *NTAG5) WriteBlocks(startBlock uint16, data []byte) error {
	if len(data) == 0 || len(data)%BlockSize != 0 {
		return fmt.Errorf("data length (%d) must be a positive multiple of %d", len(data), BlockSize)
	}

	// SRAM supports fast multi-block writes in chunks (up to 64 bytes at a time).
	if IsSRAMBlock(startBlock) {
		const maxChunkBytes = 64
		for off := 0; off < len(data); off += maxChunkBytes {
			end := off + maxChunkBytes
			if end > len(data) {
				end = len(data)
			}
			blk := startBlock + uint16(off/BlockSize)
			frame := make([]byte, 2+(end-off))
			frame[0] = byte(blk >> 8)
			frame[1] = byte(blk & 0xFF)
			copy(frame[2:], data[off:end])
			written, err := n.tr.Write(frame)
			if err != nil {
				return fmt.Errorf("WriteBlocks SRAM(0x%04X) failed: %w", blk, err)
			}
			if written != len(frame) {
				return fmt.Errorf("WriteBlocks SRAM(0x%04X) short write: %d/%d", blk, written, len(frame))
			}
		}
		return nil
	}

	// EEPROM is written one 4-byte block at a time with busy polling.
	numBlocks := len(data) / BlockSize
	for i := 0; i < numBlocks; i++ {
		var blkData [BlockSize]byte
		copy(blkData[:], data[i*BlockSize:(i+1)*BlockSize])
		if err := n.WriteBlock(startBlock+uint16(i), blkData); err != nil {
			return err
		}
	}
	return nil
}

// ReadSessionReg reads a single session register byte via I2C READ REGISTER.
// Wire format: [MEMA_H, MEMA_L, REGA] -> Repeated START -> [REGDAT]
func (n *NTAG5) ReadSessionReg(blockAddr uint16, byteOffset uint8) (byte, error) {
	if byteOffset > 3 {
		return 0, fmt.Errorf("byteOffset must be 0..3, got %d", byteOffset)
	}
	tx := []byte{byte(blockAddr >> 8), byte(blockAddr & 0xFF), byteOffset}
	rx, err := n.tr.WriteRead(tx, 1)
	if err != nil {
		return 0, fmt.Errorf("ReadSessionReg(0x%04X[%d]) failed: %w", blockAddr, byteOffset, err)
	}
	if len(rx) < 1 {
		return 0, fmt.Errorf("ReadSessionReg(0x%04X[%d]) returned 0 bytes", blockAddr, byteOffset)
	}
	return rx[0], nil
}

// ReadSessionRegBlock reads all 4 bytes of a session register block (offsets 0..3).
func (n *NTAG5) ReadSessionRegBlock(blockAddr uint16) ([4]byte, error) {
	var out [4]byte
	for i := uint8(0); i < 4; i++ {
		v, err := n.ReadSessionReg(blockAddr, i)
		if err != nil {
			return out, err
		}
		out[i] = v
	}
	return out, nil
}

// WriteSessionReg updates bits in a session register byte via I2C WRITE REGISTER.
// Only bits set to 1 in mask are overwritten by value.
// Wire format: [MEMA_H, MEMA_L, REGA, MASK, REGDAT]
func (n *NTAG5) WriteSessionReg(blockAddr uint16, byteOffset, mask, value uint8) error {
	if byteOffset > 3 {
		return fmt.Errorf("byteOffset must be 0..3, got %d", byteOffset)
	}
	tx := []byte{
		byte(blockAddr >> 8),
		byte(blockAddr & 0xFF),
		byteOffset,
		mask,
		value,
	}
	written, err := n.tr.Write(tx)
	if err != nil {
		return fmt.Errorf("WriteSessionReg(0x%04X[%d], mask=0x%02X, val=0x%02X) failed: %w", blockAddr, byteOffset, mask, value, err)
	}
	if written != len(tx) {
		return fmt.Errorf("WriteSessionReg(0x%04X[%d]) short write: %d/%d", blockAddr, byteOffset, written, len(tx))
	}
	return nil
}

// WaitEEPROMReady polls STATUS0_REG.EEPROM_WR_BUSY until the programming cycle finishes.
func (n *NTAG5) WaitEEPROMReady(timeout time.Duration) error {
	// Typical NTAG 5 EEPROM block write takes ~4-5 ms.
	time.Sleep(5 * time.Millisecond)
	deadline := time.Now().Add(timeout)
	for {
		st0, err := n.ReadSessionReg(RegStatus, 0)
		if err != nil {
			// During EEPROM write the chip may NACK I2C until write completes.
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for EEPROM (last err: %w)", err)
			}
			time.Sleep(3 * time.Millisecond)
			continue
		}
		busy := (st0 & (1 << 7)) != 0
		wrErr := (st0 & (1 << 6)) != 0
		if !busy {
			if wrErr {
				return fmt.Errorf("EEPROM_WR_ERROR flag set in STATUS0_REG (0x%02X)", st0)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for EEPROM_WR_BUSY to clear (STATUS0=0x%02X)", st0)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func IsConfigBlock(addr uint16) bool {
	return addr >= 0x1000 && addr < 0x10A0
}

func IsSRAMBlock(addr uint16) bool {
	return addr >= SRAMStartBlock && addr <= SRAMEndBlock
}

// StatusInfo holds decoded STATUS0_REG and STATUS1_REG.
type StatusInfo struct {
	Raw0 byte
	Raw1 byte

	// STATUS0_REG (0x10A0 byte 0)
	EEPROMWriteBusy  bool
	EEPROMWriteError bool
	ActiveNFCOK      bool
	PTTransferDir    bool // 0: NFC->I2C or 1: I2C->NFC (see AN12364)
	PTDataReady      bool
	VCCSupplyOK      bool
	NFCFieldOK       bool

	// STATUS1_REG (0x10A0 byte 1)
	VCCBootOK   bool
	NFCBootOK   bool
	GPIO1PadIn  bool
	GPIO0PadIn  bool
	I2CIFLocked bool
	NFCIFLocked bool
}

func (n *NTAG5) ReadStatus() (StatusInfo, error) {
	b0, err := n.ReadSessionReg(RegStatus, 0)
	if err != nil {
		return StatusInfo{}, err
	}
	b1, err := n.ReadSessionReg(RegStatus, 1)
	if err != nil {
		return StatusInfo{}, err
	}
	return DecodeStatus(b0, b1), nil
}

func DecodeStatus(b0, b1 byte) StatusInfo {
	return StatusInfo{
		Raw0:             b0,
		Raw1:             b1,
		EEPROMWriteBusy:  (b0 & (1 << 7)) != 0,
		EEPROMWriteError: (b0 & (1 << 6)) != 0,
		ActiveNFCOK:      (b0 & (1 << 5)) != 0,
		PTTransferDir:    (b0 & (1 << 4)) != 0,
		PTDataReady:      (b0 & (1 << 2)) != 0,
		VCCSupplyOK:      (b0 & (1 << 1)) != 0,
		NFCFieldOK:       (b0 & (1 << 0)) != 0,

		VCCBootOK:   (b1 & (1 << 7)) != 0,
		NFCBootOK:   (b1 & (1 << 6)) != 0,
		GPIO1PadIn:  (b1 & (1 << 5)) != 0,
		GPIO0PadIn:  (b1 & (1 << 4)) != 0,
		I2CIFLocked: (b1 & (1 << 1)) != 0,
		NFCIFLocked: (b1 & (1 << 0)) != 0,
	}
}

func (s StatusInfo) String() string {
	var flags []string
	if s.VCCSupplyOK {
		flags = append(flags, "VCC_OK")
	}
	if s.VCCBootOK {
		flags = append(flags, "VCC_BOOT_OK")
	}
	if s.NFCFieldOK {
		flags = append(flags, "NFC_FIELD_OK")
	}
	if s.NFCBootOK {
		flags = append(flags, "NFC_BOOT_OK")
	}
	if s.ActiveNFCOK {
		flags = append(flags, "ACTIVE_NFC_OK")
	}
	if s.EEPROMWriteBusy {
		flags = append(flags, "EEPROM_BUSY")
	}
	if s.EEPROMWriteError {
		flags = append(flags, "EEPROM_WR_ERR")
	}
	if s.PTDataReady {
		flags = append(flags, "PT_DATA_READY")
	}
	if s.PTTransferDir {
		flags = append(flags, "PT_DIR=1")
	}
	if s.I2CIFLocked {
		flags = append(flags, "I2C_LOCKED")
	}
	if s.NFCIFLocked {
		flags = append(flags, "NFC_LOCKED")
	}
	if len(flags) == 0 {
		flags = append(flags, "NONE")
	}
	return fmt.Sprintf("STATUS0=0x%02X STATUS1=0x%02X [%s]", s.Raw0, s.Raw1, strings.Join(flags, ", "))
}

// DecodeConfigBytes returns a readable summary of CONFIG_0, CONFIG_1, CONFIG_2 (block 0x1037 or session 0x10A1).
func DecodeConfigBytes(b0, b1, b2 byte) string {
	hostIF := (b1 >> 4) & 0x03
	hostIFName := map[byte]string{
		0: "I2C Slave/Target",
		1: "I2C Master/Controller",
		2: "GPIO/PWM",
		3: "Disabled (3-state)",
	}[hostIF]

	return fmt.Sprintf(
		"CONFIG_0=0x%02X (SRAM_COPY_EN=%d, NFC_DIS=%d, I2C_DIS=%d, AUTO_STANDBY=%d) | "+
			"CONFIG_1=0x%02X (HOST_IF=%d:%s) | CONFIG_2=0x%02X (LOCK_BLK_SUP=%d)",
		b0,
		(b0>>7)&1, (b0>>5)&1, (b0>>4)&1, b0&1,
		b1, hostIF, hostIFName,
		b2, (b2>>2)&1,
	)
}
