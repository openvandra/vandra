package api

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// The declarations load, every method is reached by its tool's name too,
// and the descriptors read from source are those of the declarations compiled in.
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
	if err := proto.Unmarshal(descriptors(), &set); err != nil {
		t.Fatal(err)
	}
	var methods int
	for _, f := range set.GetFile() {
		if f.GetName() != "vandra/app/v1/api.proto" {
			continue
		}
		if f.GetSourceCodeInfo() == nil {
			t.Fatal("descriptors read from source lost their comments")
		}
		for _, s := range f.GetService() {
			methods += len(s.GetMethod())
		}
	}
	if methods != len(Node.Methods()) {
		t.Fatalf("source declares %d methods, compiled %d: run make gen", methods, len(Node.Methods()))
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

// A token's caller is not offered the fields its requests are refused
// for, as session.create's for sessions' agents (child, via,
// wait_seconds) or a native terminal: a model that sets one, as the
// schema offered, has its call fail. Sessions' agents keep theirs; both
// choose the Node.
func TestATokensSchemaLeavesOutWhatTokensCannotSet(t *testing.T) {
	props := func(raw []byte) map[string]any {
		var s struct {
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		return s.Properties
	}
	create, _ := Node.Method("session.create")
	token, session := props(TokenSchema(create.Input)), props(Schema(create.Input))
	for _, f := range []string{"child", "via", "waitSeconds", "nativeTerminal", "forkAt"} {
		if _, ok := token[f]; ok {
			t.Errorf("a token is offered session.create's %s", f)
		}
	}
	for _, f := range []string{"agent", "cwd", "prompt", "title", "node", "from", "fork", "view"} {
		if _, ok := token[f]; !ok {
			t.Errorf("a token is not offered session.create's %s", f)
		}
	}
	if _, ok := session["node"]; !ok {
		t.Error("sessions' agents lost session.create's node")
	}
	// A permission is changed at its revision: without it, refused stale.
	update, _ := Node.Method("session.update")
	if p := props(TokenSchema(update.Input)); p["permission"] == nil || p["permissionRevision"] == nil {
		t.Errorf("a token is offered session.update's permission without its revision: %v", p)
	}
	list, _ := Node.Method("session.list")
	if p := props(TokenSchema(list.Input)); p["scope"] != nil || p["query"] != nil {
		t.Errorf("a token is offered session.list's scope or query: %v", p)
	}
}

func TestListedWindowAllowsUnknownUsageStatus(t *testing.T) {
	f := (&apppb.ListedWindow{}).ProtoReflect().Descriptor().Fields().ByName("status")
	values := kind(f, 0, answer)["enum"].([]string)
	if !slices.Contains(values, apppb.LimitStatus_LIMIT_STATUS_UNSPECIFIED.String()) {
		t.Fatalf("unknown usage status missing from %v", values)
	}
}

func TestLimitsToolDescribesAllWindowStatuses(t *testing.T) {
	method, _ := Node.ByTool("limits_list")
	for _, name := range apppb.LimitStatus_name {
		if !strings.Contains(method.Description, name) {
			t.Errorf("missing window status %s", name)
		}
	}
}

// The comments a message's fields carry in its proto file, an imported
// one as api.proto itself, are read from the source the Node embeds.
func TestCommentsAreReadFromSource(t *testing.T) {
	for _, name := range []protoreflect.FullName{
		(&apppb.Method{}).ProtoReflect().Descriptor().FullName(),
		(&apppb.Surface{}).ProtoReflect().Descriptor().FullName(),
	} {
		if Doc(name) == "" {
			t.Errorf("%s lost its comment", name)
		}
	}
}

// The source the Node embeds declares what its compiled descriptors do: a
// proto file edited without make gen fails here.
func TestSourceDeclaresWhatIsCompiled(t *testing.T) {
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(descriptors(), &set); err != nil {
		t.Fatal(err)
	}
	// The built set was one file every change to the API conflicted in: a
	// merge that keeps it brings back a file nothing reads.
	if _, err := os.Stat("catalogue.binpb"); err == nil {
		t.Error("catalogue.binpb is back: git rm it")
	}
	var compared int
	for _, f := range set.GetFile() {
		if !strings.HasPrefix(f.GetName(), "vandra/") {
			continue
		}
		compiled, err := protoregistry.GlobalFiles.FindFileByPath(f.GetName())
		if err != nil {
			t.Fatal(err)
		}
		f.SourceCodeInfo = nil
		if !proto.Equal(f, protodesc.ToFileDescriptorProto(compiled)) {
			t.Errorf("%s is not what is compiled in: run make gen", f.GetName())
		}
		compared++
	}
	if compared == 0 {
		t.Fatal("no file compared")
	}
}
