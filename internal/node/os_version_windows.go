package node

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// osVersion is Windows' version and build, such as "11 (26100)": its
// kernel says 10 for 11 too, which builds from 22000 are.
func osVersion() string {
	v := windows.RtlGetVersion()
	major := strconv.Itoa(int(v.MajorVersion))
	if v.MajorVersion == 10 && v.BuildNumber >= 22000 {
		major = "11"
	}
	return major + " (" + strconv.Itoa(int(v.BuildNumber)) + ")"
}
