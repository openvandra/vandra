package agentprocess

/*
#include <libproc.h>
#include <sys/resource.h>

static int physical(int pid, uint64_t *bytes) {
	struct rusage_info_v0 usage;
	if (proc_pid_rusage(pid, RUSAGE_INFO_V0, (rusage_info_t *)&usage) != 0) return 0;
	*bytes = usage.ri_phys_footprint;
	return 1;
}
*/
import "C"

func footprint(pid int) (uint64, bool) {
	var bytes C.uint64_t
	ok := C.physical(C.int(pid), &bytes)
	return uint64(bytes), ok != 0
}
