package api

import (
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// The declarations load, every method is reached by its tool's name too,
// and the embedded descriptors are those of the declarations compiled in.
func TestCatalogueLoads(t *testing.T) {
	if len(Node.Methods()) == 0 {
		t.Fatal("no methods declared")
	}
	for _, m := range Node.Methods() {
		if got, ok := Node.ByTool(m.Tool()); !ok || got != m {
			t.Fatalf("%s is not found by its tool name %s", m.Name, m.Tool())
		}
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(descriptors, &set); err != nil {
		t.Fatal(err)
	}
	var methods int
	for _, f := range set.GetFile() {
		if f.GetName() != "vandra/app/v1/api.proto" {
			continue
		}
		if f.GetSourceCodeInfo() == nil {
			t.Fatal("embedded descriptors lost their comments")
		}
		for _, s := range f.GetService() {
			methods += len(s.GetMethod())
		}
	}
	if methods != len(Node.Methods()) {
		t.Fatalf("embedded descriptors declare %d methods, compiled %d: run make gen", methods, len(Node.Methods()))
	}
}

func TestSurfaceMatchesTheLongestPrefix(t *testing.T) {
	if s, ok := Node.Surface(apppb.SurfaceKind_SURFACE_KIND_COLLECTION, "turns/abc"); !ok || s.Name != "turns/" {
		t.Fatalf("turns/abc: %+v %v", s, ok)
	}
	if _, ok := Node.Surface(apppb.SurfaceKind_SURFACE_KIND_COLLECTION, "messages"); ok {
		t.Fatal("an undeclared collection matched")
	}
	if s, ok := Node.Surface(apppb.SurfaceKind_SURFACE_KIND_LOG, "share/0011/transcript"); !ok || !s.Callers.Has(ByGuest) || s.Callers.Has(ByDevice) {
		t.Fatalf("share log: %+v %v", s, ok)
	}
}
