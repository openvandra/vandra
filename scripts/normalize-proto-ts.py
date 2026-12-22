"""Remove the extra blank line protoc-gen-es emits at EOF."""

from pathlib import Path


for path in Path("packages/app/src/gen").rglob("*_pb.ts"):
    data = path.read_bytes()
    if data.endswith(b"\n\n"):
        path.write_bytes(data.rstrip(b"\n") + b"\n")
