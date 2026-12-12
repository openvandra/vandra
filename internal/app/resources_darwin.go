package app

/*
#include <mach/mach.h>
#include <stdlib.h>
#include <sys/sysctl.h>
#include <unistd.h>

static int compressed(uint64_t *bytes) {
	mach_msg_type_number_t count = HOST_VM_INFO64_COUNT;
	vm_statistics64_data_t stats;
	host_t host = mach_host_self();
	kern_return_t result = host_statistics64(host, HOST_VM_INFO64, (host_info64_t)&stats, &count);
	mach_port_deallocate(mach_task_self(), host);
	if (result != KERN_SUCCESS) return 0;
	*bytes = (uint64_t)stats.compressor_page_count * getpagesize();
	return 1;
}

static int swapUsed(uint64_t *bytes) {
	struct xsw_usage swap;
	size_t len = sizeof(swap);
	if (sysctlbyname("vm.swapusage", &swap, &len, NULL, 0) != 0) return 0;
	*bytes = swap.xsu_used;
	return 1;
}
*/
import "C"

import (
	"github.com/Bowl42/vandra/internal/apppb"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
)

func readHost(r *apppb.MachineResources) {
	if total, err := unix.SysctlUint64("hw.memsize"); err == nil {
		r.TotalBytes = &total
		if percent, err := unix.SysctlUint32("kern.memorystatus_level"); err == nil && percent <= 100 {
			r.AvailableBytes = proto.Uint64(total * uint64(percent) / 100)
		}
	}
	var bytes C.uint64_t
	if C.compressed(&bytes) != 0 {
		r.CompressedBytes = proto.Uint64(uint64(bytes))
	}
	if C.swapUsed(&bytes) != 0 {
		r.SwapUsedBytes = proto.Uint64(uint64(bytes))
	}
	var load C.double
	if C.getloadavg(&load, 1) == 1 {
		r.LoadOneMinute = proto.Float64(float64(load))
	}
}
