//go:build linux

package gpio

import (
	"testing"
	"unsafe"
)

// Sizes from include/uapi/linux/gpio.h. They are part of the ioctl numbers, so
// a wrong one means ENOTTY on the Pi. Run with GOARCH=arm too.
func TestABISizes(t *testing.T) {
	for name, got := range map[string][2]uintptr{
		"gpiochip_info":        {unsafe.Sizeof(chipInfo{}), 68},
		"gpio_v2_line_config":  {unsafe.Sizeof(lineConfig{}), 272},
		"gpio_v2_line_request": {unsafe.Sizeof(lineRequest{}), 592},
		"gpio_v2_line_values":  {unsafe.Sizeof(lineValues{}), 16},
		"gpio_v2_line_info":    {unsafe.Sizeof(lineInfo{}), 256},
	} {
		if got[0] != got[1] {
			t.Errorf("%s: %d bytes, want %d", name, got[0], got[1])
		}
	}
	if off := unsafe.Offsetof(lineRequest{}.Config); off != 288 {
		t.Errorf("config at offset %d, want 288", off)
	}
}
