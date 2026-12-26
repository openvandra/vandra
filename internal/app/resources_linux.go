package app

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

func readHost(r *apppb.MachineResources) {
	if f, err := os.Open("/proc/meminfo"); err == nil {
		readMeminfo(f, r)
		_ = f.Close()
	}
	readCgroup(r)
	if f, err := os.Open("/proc/loadavg"); err == nil {
		defer func() { _ = f.Close() }()
		var load float64
		if _, err := fmt.Fscan(io.LimitReader(f, 128), &load); err == nil && load >= 0 && !math.IsInf(load, 1) {
			r.LoadOneMinute = &load
		}
	}
}

func readMeminfo(src io.Reader, r *apppb.MachineResources) {
	var total, free *uint64
	scanner := bufio.NewScanner(io.LimitReader(src, 64<<10))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		kb, err := strconv.ParseUint(fields[1], 10, 54)
		if err != nil {
			continue
		}
		bytes := kb << 10
		switch fields[0] {
		case "MemTotal:":
			r.TotalBytes = &bytes
		case "MemAvailable:":
			r.AvailableBytes = &bytes
		case "Zswap:":
			r.CompressedBytes = &bytes
		case "SwapTotal:":
			total = &bytes
		case "SwapFree:":
			free = &bytes
		}
	}
	if total != nil && free != nil && *free <= *total {
		used := *total - *free
		r.SwapUsedBytes = &used
	}
}
