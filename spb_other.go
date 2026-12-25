//go:build !windows

package main

import "fmt"

const DefaultDevicePath = `\\.\SPBNFC01`

type SPBDevice struct{}

func OpenSPBDevice(path string, verbose bool) (*SPBDevice, error) {
	return nil, fmt.Errorf("NTAG5Driver.sys access is only supported on Windows (build with GOOS=windows GOARCH=amd64)")
}

func (d *SPBDevice) Close() error                                         { return nil }
func (d *SPBDevice) OpenTarget() error                                    { return nil }
func (d *SPBDevice) CloseTarget() error                                   { return nil }
func (d *SPBDevice) LockController() error                                { return nil }
func (d *SPBDevice) UnlockController() error                              { return nil }
func (d *SPBDevice) LockConnection() error                                { return nil }
func (d *SPBDevice) UnlockConnection() error                              { return nil }
func (d *SPBDevice) WriteRead(writeData []byte, readLen int) ([]byte, error) { return nil, fmt.Errorf("unsupported OS") }
func (d *SPBDevice) FullDuplex(tx []byte, rxLen int) ([]byte, error)      { return nil, fmt.Errorf("unsupported OS") }
func (d *SPBDevice) SetGPIO(level uint8) error                            { return fmt.Errorf("unsupported OS") }
func (d *SPBDevice) Write(data []byte) (int, error)                       { return 0, fmt.Errorf("unsupported OS") }
func (d *SPBDevice) Read(readLen int) ([]byte, error)                     { return nil, fmt.Errorf("unsupported OS") }
