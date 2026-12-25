package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func usage() {
	fmt.Fprintf(os.Stderr, `ntag5tool - NXP NTAG 5 (NTP5332 / NTA5332) I2C CLI for NTAG5Driver.sys (\\.\SPBNFC01)

Usage:
  ntag5tool [global flags] <command> [args...]

Global Flags:
  -dev string   Device path (default "\\\\.\\SPBNFC01")
  -v            Verbose: print raw I2C TX/RX frames
  -lock         Lock SPB connection (0x04000414) during command and unlock on exit
  -wake         Set GPIO=0 (0x04000428) before I2C access to exit HPD (wait 10ms)

Commands:
  info                                   Read chip status, config registers, signature, and NDEF preview
  status                                 Read and decode all session registers (0x10A0..0x10AD)
  watch [interval_ms]                    Live-monitor STATUS0/STATUS1 changes (default 200ms)
  gpio <0|1>                             Write custom GPIO pin via IOCTL 0x04000428 (HPD: 0=run, 1=power-down)

  read-mem <block_hex> [count]           Read N 4-byte blocks (User: 0x0000..0x01FF, Cfg: 0x1000..0x1041, SRAM: 0x2000..0x203F)
  write-mem <block_hex> <hex> [--force-config]
                                         Write 4*N bytes starting at block_hex
  read-reg <reg_block_hex> [byte_0..3]   Read session register (0x10A0..0x10AD) via 3-byte READ REGISTER
  write-reg <reg_block_hex> <byte_0..3> <mask_hex> <val_hex>
                                         Masked write to session register via 5-byte WRITE REGISTER

  dump <file> [blocks]                   Backup User EEPROM to binary file (default 512 blocks = 2048B)
  restore <file>                         Restore User EEPROM from binary file

  ndef-read                              Read & decode Type 5 CC and NDEF records from User EEPROM
  ndef-write-uri <url> [--init-cc]       Write an NDEF URI record to User EEPROM
  ndef-write-text <text> [lang] [--init-cc]
                                         Write an NDEF UTF-8 Text record to User EEPROM

  sram-read [blocks]                     Read SRAM buffer (0x2000, default 64 blocks = 256B)
  sram-write <hex|text:...>              Write raw hex or "text:Hello" to SRAM (0x2000)

  raw-wr <tx_hex> <rx_len>               Raw IOCTL 0x04000410 (WriteRead)
  raw-write <tx_hex>                     Raw WriteFile
  raw-read <rx_len>                      Raw ReadFile

Examples:
  ntag5tool info
  ntag5tool -v -wake info
  ntag5tool dump xiaomi_backup.bin
  ntag5tool ndef-read
  ntag5tool ndef-write-uri https://example.com
  ntag5tool watch 150
  ntag5tool read-mem 0x0000 16
  ntag5tool read-reg 0x10A0
  ntag5tool gpio 0
`)
}

func main() {
	devPath := flag.String("dev", DefaultDevicePath, "SPB device path")
	verbose := flag.Bool("v", false, "Verbose I2C logging")
	useLock := flag.Bool("lock", false, "Lock SPB connection during command")
	wake := flag.Bool("wake", false, "Drive GPIO=0 before I2C operations to exit HPD")
	flag.Usage = usage
	flag.Parse()

	args := flag.Args()
	if len(args) < 1 {
		usage()
		os.Exit(1)
	}
	cmd := strings.ToLower(args[0])
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		usage()
		return
	}

	dev, err := OpenSPBDevice(*devPath, *verbose)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer dev.Close()

	if *useLock {
		if err := dev.LockConnection(); err != nil {
			fmt.Fprintf(os.Stderr, "Error locking SPB connection: %v\n", err)
			os.Exit(1)
		}
		defer func() {
			if uerr := dev.UnlockConnection(); uerr != nil {
				fmt.Fprintf(os.Stderr, "Warning: UnlockConnection failed: %v\n", uerr)
			}
		}()
	}

	if *wake && cmd != "gpio" {
		if err := dev.SetGPIO(0); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: -wake (GPIO=0) failed: %v\n", err)
		} else {
			time.Sleep(10 * time.Millisecond)
		}
	}

	tag := NewNTAG5(dev)
	if err := runCommand(cmd, args[1:], dev, tag); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		if cmd != "gpio" {
			fmt.Fprintf(os.Stderr, "Hint: If I2C returned NACK/timeout, chip may be in Hard Power Down (try `-wake` or `ntag5tool gpio 0`), or Xiaomi PC Manager may be accessing the bus.\n")
		}
		os.Exit(1)
	}
}

func runCommand(cmd string, args []string, dev *SPBDevice, tag *NTAG5) error {
	switch cmd {
	case "gpio":
		if len(args) != 1 {
			return fmt.Errorf("usage: gpio <0|1>")
		}
		v, err := strconv.ParseUint(args[0], 0, 8)
		if err != nil || v > 1 {
			return fmt.Errorf("gpio level must be 0 or 1")
		}
		if err := dev.SetGPIO(uint8(v)); err != nil {
			return err
		}
		fmt.Printf("GPIO set to %d (IOCTL 0x%08X)\n", v, 0x04000428)
		return nil

	case "info":
		return cmdInfo(tag)

	case "status":
		return cmdStatus(tag)

	case "watch":
		interval := 200 * time.Millisecond
		if len(args) >= 1 {
			ms, err := strconv.Atoi(args[0])
			if err != nil || ms < 20 {
				return fmt.Errorf("invalid interval_ms (must be >= 20)")
			}
			interval = time.Duration(ms) * time.Millisecond
		}
		return cmdWatch(tag, interval)

	case "read-mem":
		if len(args) < 1 || len(args) > 2 {
			return fmt.Errorf("usage: read-mem <block_hex> [count]")
		}
		blk, err := parseUint16(args[0])
		if err != nil {
			return err
		}
		cnt := 1
		if len(args) == 2 {
			cnt, err = strconv.Atoi(args[1])
			if err != nil || cnt <= 0 {
				return fmt.Errorf("invalid count: %s", args[1])
			}
		}
		data, err := tag.ReadBlocks(blk, cnt)
		if err != nil {
			return err
		}
		printHexDump(blk, data)
		return nil

	case "write-mem":
		if len(args) < 2 {
			return fmt.Errorf("usage: write-mem <block_hex> <hex_bytes> [--force-config]")
		}
		blk, err := parseUint16(args[0])
		if err != nil {
			return err
		}
		data, err := parseHexBytes(args[1])
		if err != nil {
			return err
		}
		forceCfg := hasFlag(args[2:], "--force-config")
		if len(data)%BlockSize != 0 {
			return fmt.Errorf("data length (%d bytes) must be a multiple of 4 bytes", len(data))
		}
		endBlk := blk + uint16(len(data)/BlockSize) - 1
		if (IsConfigBlock(blk) || IsConfigBlock(endBlk)) && !forceCfg {
			return fmt.Errorf("refusing to write Configuration EEPROM (0x%04X..0x%04X) without --force-config (misconfiguration can disable I2C!)", blk, endBlk)
		}
		if err := tag.WriteBlocks(blk, data); err != nil {
			return err
		}
		fmt.Printf("Wrote %d bytes (%d block(s)) at 0x%04X\n", len(data), len(data)/BlockSize, blk)
		return nil

	case "read-reg":
		if len(args) < 1 || len(args) > 2 {
			return fmt.Errorf("usage: read-reg <reg_block_hex> [byte_0..3]")
		}
		blk, err := parseUint16(args[0])
		if err != nil {
			return err
		}
		if len(args) == 2 {
			off, err := strconv.ParseUint(args[1], 0, 8)
			if err != nil || off > 3 {
				return fmt.Errorf("byte offset must be 0..3")
			}
			v, err := tag.ReadSessionReg(blk, uint8(off))
			if err != nil {
				return err
			}
			fmt.Printf("REG 0x%04X[%d] = 0x%02X (0b%08b)\n", blk, off, v, v)
			return nil
		}
		vals, err := tag.ReadSessionRegBlock(blk)
		if err != nil {
			return err
		}
		fmt.Printf("REG 0x%04X = %02X %02X %02X %02X\n", blk, vals[0], vals[1], vals[2], vals[3])
		return nil

	case "write-reg":
		if len(args) != 4 {
			return fmt.Errorf("usage: write-reg <reg_block_hex> <byte_0..3> <mask_hex> <val_hex>")
		}
		blk, err := parseUint16(args[0])
		if err != nil {
			return err
		}
		off, err := strconv.ParseUint(args[1], 0, 8)
		if err != nil || off > 3 {
			return fmt.Errorf("byte offset must be 0..3")
		}
		mask, err := parseUint8(args[2])
		if err != nil {
			return err
		}
		val, err := parseUint8(args[3])
		if err != nil {
			return err
		}
		if err := tag.WriteSessionReg(blk, uint8(off), mask, val); err != nil {
			return err
		}
		after, err := tag.ReadSessionReg(blk, uint8(off))
		if err != nil {
			fmt.Printf("Wrote REG 0x%04X[%d] (mask=0x%02X, val=0x%02X)\n", blk, off, mask, val)
			return nil
		}
		fmt.Printf("Wrote REG 0x%04X[%d] (mask=0x%02X, val=0x%02X) -> now 0x%02X (0b%08b)\n", blk, off, mask, val, after, after)
		return nil

	case "dump":
		if len(args) < 1 || len(args) > 2 {
			return fmt.Errorf("usage: dump <output_file> [blocks]")
		}
		outFile := args[0]
		blocks := UserMemTotalBytes / BlockSize
		if len(args) == 2 {
			var err error
			blocks, err = strconv.Atoi(args[1])
			if err != nil || blocks <= 0 {
				return fmt.Errorf("invalid blocks: %s", args[1])
			}
		}
		data, err := tag.ReadBlocks(UserMemStartBlock, blocks)
		if err != nil {
			return err
		}
		if err := os.WriteFile(outFile, data, 0644); err != nil {
			return err
		}
		fmt.Printf("Dumped %d bytes (%d blocks) of User EEPROM to %s\n", len(data), blocks, outFile)
		return nil

	case "restore":
		if len(args) != 1 {
			return fmt.Errorf("usage: restore <input_file>")
		}
		data, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		if len(data) == 0 || len(data)%BlockSize != 0 || len(data) > UserMemTotalBytes {
			return fmt.Errorf("invalid backup size %d (must be 4..%d and multiple of 4)", len(data), UserMemTotalBytes)
		}
		fmt.Printf("Restoring %d bytes (%d blocks) to User EEPROM...\n", len(data), len(data)/BlockSize)
		if err := tag.WriteBlocks(UserMemStartBlock, data); err != nil {
			return err
		}
		fmt.Println("Restore completed successfully.")
		return nil

	case "ndef-read":
		return cmdNDEFRead(tag)

	case "ndef-write-uri":
		if len(args) < 1 {
			return fmt.Errorf("usage: ndef-write-uri <url> [--init-cc]")
		}
		initCC := hasFlag(args[1:], "--init-cc")
		ndef := BuildNDEFURI(args[0])
		return writeNDEFToTag(tag, ndef, initCC)

	case "ndef-write-text":
		if len(args) < 1 {
			return fmt.Errorf("usage: ndef-write-text <text> [lang] [--init-cc]")
		}
		initCC := hasFlag(args[1:], "--init-cc")
		lang := "en"
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "--") {
				lang = a
				break
			}
		}
		ndef := BuildNDEFText(args[0], lang)
		return writeNDEFToTag(tag, ndef, initCC)

	case "sram-read":
		blocks := SRAMTotalBytes / BlockSize
		if len(args) >= 1 {
			var err error
			blocks, err = strconv.Atoi(args[0])
			if err != nil || blocks <= 0 || blocks > 64 {
				return fmt.Errorf("blocks must be 1..64")
			}
		}
		data, err := tag.ReadBlocks(SRAMStartBlock, blocks)
		if err != nil {
			return err
		}
		printHexDump(SRAMStartBlock, data)
		return nil

	case "sram-write":
		if len(args) != 1 {
			return fmt.Errorf("usage: sram-write <hex|text:...>")
		}
		var payload []byte
		if strings.HasPrefix(args[0], "text:") {
			payload = []byte(strings.TrimPrefix(args[0], "text:"))
		} else {
			var err error
			payload, err = parseHexBytes(args[0])
			if err != nil {
				return err
			}
		}
		for len(payload)%BlockSize != 0 {
			payload = append(payload, 0x00)
		}
		if len(payload) == 0 || len(payload) > SRAMTotalBytes {
			return fmt.Errorf("SRAM payload must be 1..%d bytes", SRAMTotalBytes)
		}
		if err := tag.WriteBlocks(SRAMStartBlock, payload); err != nil {
			return err
		}
		fmt.Printf("Wrote %d bytes (%d blocks) to SRAM at 0x%04X\n", len(payload), len(payload)/BlockSize, SRAMStartBlock)
		return nil

	case "raw-wr":
		if len(args) != 2 {
			return fmt.Errorf("usage: raw-wr <tx_hex> <rx_len>")
		}
		tx, err := parseHexBytes(args[0])
		if err != nil {
			return err
		}
		rxLen, err := strconv.Atoi(args[1])
		if err != nil || rxLen <= 0 {
			return fmt.Errorf("invalid rx_len: %s", args[1])
		}
		rx, err := dev.WriteRead(tx, rxLen)
		if err != nil {
			return err
		}
		fmt.Printf("RX (%d bytes): % X\n", len(rx), rx)
		return nil

	case "raw-write":
		if len(args) != 1 {
			return fmt.Errorf("usage: raw-write <tx_hex>")
		}
		tx, err := parseHexBytes(args[0])
		if err != nil {
			return err
		}
		n, err := dev.Write(tx)
		if err != nil {
			return err
		}
		fmt.Printf("TX wrote %d bytes\n", n)
		return nil

	case "raw-read":
		if len(args) != 1 {
			return fmt.Errorf("usage: raw-read <rx_len>")
		}
		rxLen, err := strconv.Atoi(args[0])
		if err != nil || rxLen <= 0 {
			return fmt.Errorf("invalid rx_len: %s", args[1])
		}
		rx, err := dev.Read(rxLen)
		if err != nil {
			return err
		}
		fmt.Printf("RX (%d bytes): % X\n", len(rx), rx)
		return nil

	default:
		return fmt.Errorf("unknown command %q (run `ntag5tool help`)", cmd)
	}
}

func cmdInfo(tag *NTAG5) error {
	fmt.Println("=== NTAG 5 (NTP5332 / NTA5332) Diagnostics ===")

	st, err := tag.ReadStatus()
	if err != nil {
		return err
	}
	fmt.Printf("Session Status (0x10A0): %s\n", st)

	if cfgReg, err := tag.ReadSessionRegBlock(RegConfig); err == nil {
		fmt.Printf("Session Config (0x10A1): %s\n", DecodeConfigBytes(cfgReg[0], cfgReg[1], cfgReg[2]))
	} else {
		fmt.Printf("Session Config (0x10A1): <err: %v>\n", err)
	}

	if cfgBlk, err := tag.ReadBlocks(CfgConfig, 9); err == nil {
		// 0x1037 .. 0x103F (9 blocks = 36 bytes)
		fmt.Printf("EEPROM  Config (0x1037): %s\n", DecodeConfigBytes(cfgBlk[0], cfgBlk[1], cfgBlk[2]))
		wdtOff := (CfgWDT - CfgConfig) * BlockSize
		ehedOff := (CfgEHED - CfgConfig) * BlockSize
		i2cOff := (CfgI2CTarget - CfgConfig) * BlockSize
		secOff := (CfgSecConf - CfgConfig) * BlockSize
		fmt.Printf("WDT Config     (0x103C): % X\n", cfgBlk[wdtOff:wdtOff+4])
		fmt.Printf("EH/ED Config   (0x103D): % X (ED_CONFIG=0x%02X)\n", cfgBlk[ehedOff:ehedOff+4], cfgBlk[ehedOff+2])
		fmt.Printf("I2C Target Cfg (0x103E): % X (7-bit SlaveAddr=0x%02X)\n", cfgBlk[i2cOff:i2cOff+4], cfgBlk[i2cOff])
		fmt.Printf("Security Cfg   (0x103F): % X\n", cfgBlk[secOff:secOff+4])
	} else {
		fmt.Printf("Config EEPROM  (0x1037..0x103F): <err: %v>\n", err)
	}

	if sig, err := tag.ReadBlocks(CfgOrigSigStart, 8); err == nil {
		fmt.Printf("ECC Orig Sig   (0x1000..0x1007): %X\n", sig)
	}

	if head, err := tag.ReadBlocks(UserMemStartBlock, 16); err == nil {
		cc := ParseType5CC(head)
		fmt.Printf("User EEPROM CC (0x0000): %s\n", cc)
		if _, ndef, err := ExtractNDEFFromType5(head); err == nil {
			if recs, rerr := ParseNDEFMessage(ndef); rerr == nil && len(recs) > 0 {
				fmt.Printf("NDEF Preview (%d record(s)):\n", len(recs))
				for idx, r := range recs {
					fmt.Printf("  [%d] %s\n", idx, r.Describe())
				}
			}
		} else {
			fmt.Printf("First 64B of User EEPROM:\n")
			printHexDump(UserMemStartBlock, head)
		}
	} else {
		fmt.Printf("User EEPROM    (0x0000): <err: %v>\n", err)
	}
	return nil
}

func cmdStatus(tag *NTAG5) error {
	regs := []struct {
		addr uint16
		name string
	}{
		{RegStatus, "STATUS_REG"},
		{RegConfig, "CONFIG_REG"},
		{RegSyncDataBlock, "SYNC_DATA_BLOCK_REG"},
		{RegPWMGPIOConfig, "PWM_GPIO_CONFIG_REG"},
		{RegPWM0OnOff, "PWM0_ON_OFF_REG"},
		{RegPWM1OnOff, "PWM1_ON_OFF_REG"},
		{RegWDTConfig, "WDT_CONFIG_REG"},
		{RegEHConfig, "EH_CONFIG_REG"},
		{RegEDConfig, "ED_CONFIG_REG"},
		{RegI2CTargetConfig, "I2C_TARGET_CONFIG_REG"},
		{RegResetGen, "RESET_GEN_REG"},
		{RegEDIntrClear, "ED_INTR_CLEAR_REG"},
		{RegI2CMConfig, "I2C_M_CONFIG_REG"},
		{RegI2CMStatus, "I2C_M_STATUS_REG"},
	}

	for _, r := range regs {
		b, err := tag.ReadSessionRegBlock(r.addr)
		if err != nil {
			fmt.Printf("0x%04X %-22s: <err: %v>\n", r.addr, r.name, err)
			continue
		}
		extra := ""
		switch r.addr {
		case RegStatus:
			extra = "  -> " + DecodeStatus(b[0], b[1]).String()
		case RegConfig:
			extra = "  -> " + DecodeConfigBytes(b[0], b[1], b[2])
		}
		fmt.Printf("0x%04X %-22s: %02X %02X %02X %02X%s\n", r.addr, r.name, b[0], b[1], b[2], b[3], extra)
	}
	return nil
}

func cmdWatch(tag *NTAG5, interval time.Duration) error {
	fmt.Printf("Watching NTAG 5 STATUS_REG every %v (Ctrl+C to stop)...\n", interval)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	var lastRaw [2]byte
	first := true
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		st, err := tag.ReadStatus()
		now := time.Now().Format("15:04:05.000")
		if err != nil {
			fmt.Printf("[%s] READ ERR: %v\n", now, err)
		} else if first || st.Raw0 != lastRaw[0] || st.Raw1 != lastRaw[1] {
			fmt.Printf("[%s] %s\n", now, st)
			lastRaw[0], lastRaw[1] = st.Raw0, st.Raw1
			first = false
		}

		select {
		case <-sigCh:
			fmt.Println("\nStopped.")
			return nil
		case <-ticker.C:
		}
	}
}

func cmdNDEFRead(tag *NTAG5) error {
	mem, err := tag.ReadBlocks(UserMemStartBlock, 128) // First 512 bytes first
	if err != nil {
		return err
	}
	cc := ParseType5CC(mem)
	fmt.Printf("Capability Container: %s\n", cc)
	if !cc.Valid {
		fmt.Println("Raw first 64 bytes:")
		printHexDump(UserMemStartBlock, mem[:64])
		return nil
	}

	// If CC indicates >512 bytes and TLV doesn't fit in 512 bytes, read full 2048B.
	_, ndef, err := ExtractNDEFFromType5(mem)
	if err != nil && cc.DataAreaBytes > len(mem) {
		mem, err = tag.ReadBlocks(UserMemStartBlock, UserMemTotalBytes/BlockSize)
		if err != nil {
			return err
		}
		_, ndef, err = ExtractNDEFFromType5(mem)
	}
	if err != nil {
		fmt.Printf("NDEF Parse Notice: %v\n", err)
		fmt.Println("Raw first 128 bytes:")
		printHexDump(UserMemStartBlock, mem[:128])
		return nil
	}

	fmt.Printf("NDEF Message (%d bytes): % X\n", len(ndef), ndef)
	recs, err := ParseNDEFMessage(ndef)
	if err != nil {
		return fmt.Errorf("ParseNDEFMessage failed: %w", err)
	}
	for i, r := range recs {
		fmt.Printf("  Record #%d: %s\n", i+1, r.Describe())
	}
	return nil
}

func writeNDEFToTag(tag *NTAG5, ndef []byte, initCC bool) error {
	head, err := tag.ReadBlocks(UserMemStartBlock, 2)
	if err != nil {
		return err
	}
	cc := ParseType5CC(head)

	var startBlock uint16
	if initCC || !cc.Valid {
		// Initialize a widely compatible 4-byte Type 5 CC (Magic=0xE1, v1.0 R/W=0x40, MLEN=0x7F -> 1016B, ReadMulti=0x01)
		defaultCC := [4]byte{0xE1, 0x40, 0x7F, 0x01}
		fmt.Printf("Writing 4-byte Type 5 CC at 0x0000: % X\n", defaultCC)
		if err := tag.WriteBlock(UserMemStartBlock, defaultCC); err != nil {
			return err
		}
		startBlock = 1
	} else {
		fmt.Printf("Preserving existing CC: %s\n", cc)
		startBlock = uint16(cc.SizeBytes / BlockSize)
	}

	tlv := WrapType5NDEFTLV(ndef)
	if int(startBlock)*BlockSize+len(tlv) > UserMemTotalBytes {
		return fmt.Errorf("NDEF TLV (%d bytes) exceeds User EEPROM capacity", len(tlv))
	}
	if err := tag.WriteBlocks(startBlock, tlv); err != nil {
		return err
	}
	fmt.Printf("Wrote NDEF message (%dB NDEF, %dB TLV) starting at block 0x%04X.\n", len(ndef), len(tlv), startBlock)
	return nil
}

func printHexDump(startBlock uint16, data []byte) {
	for off := 0; off < len(data); off += 16 {
		end := off + 16
		if end > len(data) {
			end = len(data)
		}
		blk := startBlock + uint16(off/BlockSize)
		var hexParts []string
		var ascii strings.Builder
		for i := off; i < off+16; i++ {
			if i < end {
				b := data[i]
				hexParts = append(hexParts, fmt.Sprintf("%02X", b))
				if b >= 32 && b < 127 {
					ascii.WriteByte(b)
				} else {
					ascii.WriteByte('.')
				}
			} else {
				hexParts = append(hexParts, "  ")
			}
		}
		fmt.Printf("0x%04X (+0x%04X): %s %s %s %s  |%s|\n",
			blk, off,
			strings.Join(hexParts[0:4], " "),
			strings.Join(hexParts[4:8], " "),
			strings.Join(hexParts[8:12], " "),
			strings.Join(hexParts[12:16], " "),
			ascii.String(),
		)
	}
}

func parseUint16(s string) (uint16, error) {
	s = strings.TrimSpace(s)
	v, err := strconv.ParseUint(s, 0, 16)
	if err != nil {
		// Also accept bare hex without 0x prefix
		v, err = strconv.ParseUint(s, 16, 16)
		if err != nil {
			return 0, fmt.Errorf("invalid 16-bit address %q", s)
		}
	}
	return uint16(v), nil
}

func parseUint8(s string) (uint8, error) {
	s = strings.TrimSpace(s)
	v, err := strconv.ParseUint(s, 0, 8)
	if err != nil {
		v, err = strconv.ParseUint(s, 16, 8)
		if err != nil {
			return 0, fmt.Errorf("invalid 8-bit value %q", s)
		}
	}
	return uint8(v), nil
}

func parseHexBytes(s string) ([]byte, error) {
	clean := strings.NewReplacer(" ", "", ":", "", "-", "", "_", "", "0x", "", "0X", "").Replace(s)
	if len(clean) == 0 {
		return nil, fmt.Errorf("empty hex string")
	}
	b, err := hex.DecodeString(clean)
	if err != nil {
		return nil, fmt.Errorf("invalid hex string %q: %w", s, err)
	}
	return b, nil
}

func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}
