package api

import (
	"context"
	"io"
	"sync"

	"github.com/bufbuild/protocompile"
	"github.com/bufbuild/protocompile/protoutil"
	"github.com/openvandra/vandra/internal/apppb"
	protosource "github.com/openvandra/vandra/proto"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// descriptors are api.proto's file and those it imports, with their
// comments, as a FileDescriptorSet in which a file follows those it
// imports. They are read once, from the embedded source, as a Node starts
// and registers its tools: the compiled descriptors have no comments, and
// a built set of them is one binary file every change to the API would
// conflict in.
var descriptors = sync.OnceValue(func() []byte {
	b, err := readDescriptors()
	if err != nil {
		panic(err)
	}
	return b
})

func readDescriptors() ([]byte, error) {
	c := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
			Accessor: func(path string) (io.ReadCloser, error) { return protosource.Files.Open(path) },
		}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	files, err := c.Compile(context.Background(), apppb.File_vandra_app_v1_api_proto.Path())
	if err != nil {
		return nil, err
	}
	var set descriptorpb.FileDescriptorSet
	seen := map[string]bool{}
	var add func(f protoreflect.FileDescriptor)
	add = func(f protoreflect.FileDescriptor) {
		if seen[f.Path()] {
			return
		}
		seen[f.Path()] = true
		for i := range f.Imports().Len() {
			add(f.Imports().Get(i).FileDescriptor)
		}
		set.File = append(set.File, protoutil.ProtoFromFileDescriptor(f))
	}
	for _, f := range files {
		add(f)
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(&set)
}
