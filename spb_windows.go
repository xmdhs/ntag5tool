//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	DefaultDevicePath = `\\.\SPBNFC01`

	// IOCTL codes confirmed from NTAG5Driver.sys (METHOD_BUFFERED)
	IOCTLOpen             uint32 = 0x04000400 // IOCTL_SPBTESTTOOL_OPEN
	IOCTLClose            uint32 = 0x04000404 // IOCTL_SPBTESTTOOL_CLOSE
	IOCTLLockController   uint32 = 0x04000408 // IOCTL_SPB_LOCK_CONTROLLER
	IOCTLUnlockController uint32 = 0x0400040C // IOCTL_SPB_UNLOCK_CONTROLLER
	IOCTLWriteRead        uint32 = 0x04000410 // IOCTL_SPB_EXECUTE_SEQUENCE (Write-Read)
	IOCTLLockConnection   uint32 = 0x04000414 // IOCTL_SPB_LOCK_CONNECTION
	IOCTLUnlockConnection uint32 = 0x04000418 // IOCTL_SPB_UNLOCK_CONNECTION
	IOCTLFullDuplex       uint32 = 0x04000424 // IOCTL_SPB_FULL_DUPLEX
	IOCTLGPIOWrite        uint32 = 0x04000428 // Custom GPIO write (1 byte: 0 or 1)
)

// SPBDevice wraps a Windows handle to \\.\SPBNFC01.
type SPBDevice struct {
	handle  syscall.Handle
	path    string
	verbose bool
}

// OpenSPBDevice opens the NTAG5 SPB device handle.
func OpenSPBDevice(path string, verbose bool) (*SPBDevice, error) {
	if path == "" {
		path = DefaultDevicePath
	}
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("invalid device path %q: %w", path, err)
	}

	h, err := syscall.CreateFile(
		pathPtr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil,
		syscall.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("CreateFile(%s) failed: %w (hint: try running as Administrator or check if Xiaomi PC Manager holds exclusive access)", path, err)
	}

	dev := &SPBDevice{
		handle:  h,
		path:    path,
		verbose: verbose,
	}
	return dev, nil
}

// Close closes the underlying Windows handle.
func (d *SPBDevice) Close() error {
	if d == nil || d.handle == 0 || d.handle == syscall.InvalidHandle {
		return nil
	}
	err := syscall.CloseHandle(d.handle)
	d.handle = syscall.InvalidHandle
	return err
}

func (d *SPBDevice) ioctl(code uint32, inBuf, outBuf []byte) (int, error) {
	var inPtr *byte
	var inLen uint32
	if len(inBuf) > 0 {
		inPtr = &inBuf[0]
		inLen = uint32(len(inBuf))
	}

	var outPtr *byte
	var outLen uint32
	if len(outBuf) > 0 {
		outPtr = &outBuf[0]
		outLen = uint32(len(outBuf))
	}

	var returned uint32
	err := syscall.DeviceIoControl(
		d.handle,
		code,
		inPtr,
		inLen,
		outPtr,
		outLen,
		&returned,
		nil,
	)
	if err != nil {
		return int(returned), fmt.Errorf("DeviceIoControl(0x%08X) failed: %w", code, err)
	}
	return int(returned), nil
}

// OpenTarget sends IOCTL_SPBTESTTOOL_OPEN (0x04000400).
func (d *SPBDevice) OpenTarget() error {
	_, err := d.ioctl(IOCTLOpen, nil, nil)
	return err
}

// CloseTarget sends IOCTL_SPBTESTTOOL_CLOSE (0x04000404).
func (d *SPBDevice) CloseTarget() error {
	_, err := d.ioctl(IOCTLClose, nil, nil)
	return err
}

// LockController locks the SPB controller (0x04000408). Must be paired with UnlockController.
func (d *SPBDevice) LockController() error {
	_, err := d.ioctl(IOCTLLockController, nil, nil)
	return err
}

// UnlockController unlocks the SPB controller (0x0400040C).
func (d *SPBDevice) UnlockController() error {
	_, err := d.ioctl(IOCTLUnlockController, nil, nil)
	return err
}

// LockConnection locks the SPB connection (0x04000414). Must be paired with UnlockConnection.
func (d *SPBDevice) LockConnection() error {
	_, err := d.ioctl(IOCTLLockConnection, nil, nil)
	return err
}

// UnlockConnection unlocks the SPB connection (0x04000418).
func (d *SPBDevice) UnlockConnection() error {
	_, err := d.ioctl(IOCTLUnlockConnection, nil, nil)
	return err
}

// WriteRead performs an atomic I2C Write-then-RepeatedStart-Read via IOCTL 0x04000410.
func (d *SPBDevice) WriteRead(writeData []byte, readLen int) ([]byte, error) {
	if len(writeData) == 0 {
		return nil, fmt.Errorf("WriteRead requires non-empty writeData")
	}
	if readLen <= 0 {
		return nil, fmt.Errorf("WriteRead requires readLen > 0")
	}
	outBuf := make([]byte, readLen)
	if d.verbose {
		fmt.Printf("[I2C WR] TX (%d): % X\n", len(writeData), writeData)
	}
	n, err := d.ioctl(IOCTLWriteRead, writeData, outBuf)
	if err != nil {
		return nil, err
	}
	if d.verbose {
		fmt.Printf("[I2C WR] RX (%d/%d): % X\n", n, readLen, outBuf[:n])
	}
	return outBuf[:n], nil
}

// FullDuplex performs a full-duplex transfer via IOCTL 0x04000424.
func (d *SPBDevice) FullDuplex(tx []byte, rxLen int) ([]byte, error) {
	outBuf := make([]byte, rxLen)
	n, err := d.ioctl(IOCTLFullDuplex, tx, outBuf)
	if err != nil {
		return nil, err
	}
	return outBuf[:n], nil
}

// SetGPIO writes 0 or 1 to the custom GPIO pin via IOCTL 0x04000428 (HPD/enable pin).
func (d *SPBDevice) SetGPIO(level uint8) error {
	if level > 1 {
		return fmt.Errorf("GPIO level must be 0 or 1, got %d", level)
	}
	buf := []byte{level}
	if d.verbose {
		fmt.Printf("[GPIO] Write level=%d (IOCTL 0x%08X)\n", level, IOCTLGPIOWrite)
	}
	_, err := d.ioctl(IOCTLGPIOWrite, buf, nil)
	return err
}

// Write sends raw bytes over I2C using WriteFile.
func (d *SPBDevice) Write(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	if d.verbose {
		fmt.Printf("[I2C W ] TX (%d): % X\n", len(data), data)
	}
	var written uint32
	err := syscall.WriteFile(d.handle, data, &written, nil)
	if err != nil {
		return int(written), fmt.Errorf("WriteFile failed: %w", err)
	}
	return int(written), nil
}

// Read receives raw bytes over I2C using ReadFile.
func (d *SPBDevice) Read(readLen int) ([]byte, error) {
	if readLen <= 0 {
		return nil, fmt.Errorf("Read requires readLen > 0")
	}
	buf := make([]byte, readLen)
	var done uint32
	err := syscall.ReadFile(d.handle, buf, &done, nil)
	if err != nil {
		return nil, fmt.Errorf("ReadFile failed: %w", err)
	}
	if d.verbose {
		fmt.Printf("[I2C R ] RX (%d/%d): % X\n", done, readLen, buf[:done])
	}
	return buf[:done], nil
}

// Keep unsafe imported if needed for future struct marshaling checks.
var _ = unsafe.Sizeof(0)
