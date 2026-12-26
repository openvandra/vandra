package app

import (
	"encoding/binary"

	"github.com/openvandra/vandra/internal/apppb"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
)

func readHost(r *apppb.MachineResources) {
	if total := sessionMemory(); total != 0 {
		r.TotalBytes = &total
		if percent, err := unix.SysctlUint32("kern.memorystatus_level"); err == nil && percent <= 100 {
			r.AvailableBytes = proto.Uint64((total*uint64(percent) + 99) / 100)
		}
	}
	if compressed, err := unix.SysctlUint64("vm.compressor_bytes_used"); err == nil {
		r.CompressedBytes = &compressed
	}
	// xsw_usage starts with total, available and used bytes.
	if swap, err := unix.SysctlRaw("vm.swapusage"); err == nil && len(swap) >= 24 {
		r.SwapUsedBytes = proto.Uint64(binary.NativeEndian.Uint64(swap[16:]))
	}
	// Darwin struct loadavg holds three uint32 samples and a long scale.
	if load, err := unix.SysctlRaw("vm.loadavg"); err == nil && len(load) >= 24 {
		if scale := binary.NativeEndian.Uint64(load[16:]); scale != 0 {
			r.LoadOneMinute = proto.Float64(float64(binary.NativeEndian.Uint32(load)) / float64(scale))
		}
	}
}
