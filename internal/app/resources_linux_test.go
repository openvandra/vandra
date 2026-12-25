package app

import (
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestResourceMeminfo(t *testing.T) {
	r := new(apppb.MachineResources)
	readMeminfo(strings.NewReader("MemTotal: 8000 kB\nMemAvailable: 0 kB\nSwapFree: 200 kB\nSwapTotal: 300 kB\nZswap: 20 kB"), r)
	if r.GetTotalBytes() != 8000*1024 || r.AvailableBytes == nil || r.GetAvailableBytes() != 0 || r.GetSwapUsedBytes() != 100*1024 || r.GetCompressedBytes() != 20*1024 {
		t.Fatal(r)
	}
	r = new(apppb.MachineResources)
	readMeminfo(strings.NewReader("MemFree: 50 kB\nMemTotal: bad kB\nSwapFree: 300 kB\nSwapTotal: 200 kB"), r)
	if r.TotalBytes != nil || r.AvailableBytes != nil || r.SwapUsedBytes != nil {
		t.Fatal(r)
	}
}
