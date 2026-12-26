package app

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestCgroupMemoryNestedLimits(t *testing.T) {
	root := fstest.MapFS{
		"slice/node/memory.max":     {Data: []byte("100\n")},
		"slice/node/memory.current": {Data: []byte("99\n")},
		"slice/node/memory.stat":    {Data: []byte("anon 50\ninactive_file 10\n")},
		"slice/memory.max":          {Data: []byte("500\n")},
		"slice/memory.current":      {Data: []byte("501\n")},
		"slice/memory.stat":         {Data: []byte("inactive_file 0\n")},
	}
	sample := func() *apppb.MachineResources {
		r := &apppb.MachineResources{TotalBytes: proto.Uint64(1000), AvailableBytes: proto.Uint64(800)}
		groupMemory(r, strings.NewReader("1:cpu:/other\n0::/slice/node\n"), root)
		return r
	}
	r := sample()
	if r.GetCgroupLimitBytes() != 100 || !criticalMemory(r) || r.GetCgroupAvailableBytes() != 0 ||
		r.GetAvailableBytes() != 800 || recordMemory(nil, r)[0].AvailableBytes != 0 {
		t.Fatalf("over-limit parent did not constrain the Node: %v", r)
	}
	root["slice/memory.current"].Data = []byte("480")
	r = sample()
	if !criticalMemory(r) || r.GetCgroupAvailableBytes() != 11 {
		t.Fatalf("lost parent pressure or leaf capacity: %v", r)
	}
	root["slice/memory.current"].Data = []byte("250")
	r = sample()
	if r.GetCgroupLimitBytes() != 100 || criticalMemory(r) || r.GetCgroupAvailableBytes() != 11 {
		t.Fatalf("did not account for inactive file cache after recovery: %v", r)
	}
	r.AvailableBytes = proto.Uint64(35)
	if !criticalMemory(r) {
		t.Fatal("an idle cgroup hid host pressure")
	}
}

func TestCgroupMemoryNamespaceAndMissingReadings(t *testing.T) {
	root := fstest.MapFS{
		"memory.max":     {Data: []byte("100")},
		"memory.current": {Data: []byte("99")},
		"memory.stat":    {Data: []byte("inactive_file 0")},
	}
	sample := func(line string) *apppb.MachineResources {
		r := new(apppb.MachineResources)
		groupMemory(r, strings.NewReader(line), root)
		return r
	}
	if r := sample("0::/"); !criticalMemory(r) || r.GetCgroupAvailableBytes() != 1 {
		t.Fatalf("missed private namespace root: %v", r)
	}
	for _, line := range []string{"0::/../node", "4:memory:/", "0::/a/../../"} {
		if sample(line).CgroupLimitBytes != nil {
			t.Errorf("accepted membership %q", line)
		}
	}
	for file, bad := range map[string]string{"memory.max": "max", "memory.stat": "inactive_file 120", "memory.current": "bad"} {
		saved := root[file].Data
		root[file].Data = []byte(bad)
		if r := sample("0::/"); criticalMemory(r) || r.CgroupLimitBytes != nil || r.CgroupAvailableBytes != nil {
			t.Fatalf("invalid %s changed policy: %v", file, r)
		}
		root[file].Data = saved
	}
}

func TestAgentScopeChecksTheLeafBeforeStarting(t *testing.T) {
	root := fstest.MapFS{
		"slice/memory.high":       {Data: []byte("80\n")},
		"slice/memory.max":        {Data: []byte("100\n")},
		"slice/node/memory.high":  {Data: []byte("max\n")},
		"slice/node/memory.max":   {Data: []byte("max\n")},
		"slice/agent/memory.high": {Data: []byte("80\n")},
		"slice/agent/memory.max":  {Data: []byte("100\n")},
	}
	check := func(name string, high, limit uint64) error {
		parent, err := checkMemoryLeaf(strings.NewReader("0::/slice/"+name+"\n"), root, high, limit)
		if err == nil && parent != "slice" {
			t.Fatal(parent)
		}
		return err
	}
	if err := check("node", 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := check("agent", 80, 100); err != nil {
		t.Fatal(err)
	}
	if check("agent", 0, 0) == nil || check("node", 80, 100) == nil {
		t.Fatal("accepted moving out of a limited service or relying on a parent limit")
	}
	if check("agent", 70, 100) == nil || check("agent", 80, 90) == nil {
		t.Fatal("accepted a scope with a different memory limit")
	}
	delete(root, "slice/agent/memory.high")
	if check("agent", 80, 100) == nil {
		t.Fatal("accepted a missing memory controller")
	}
}
