#!/bin/sh
set -eu
cd "$(dirname "$0")"
python3 prepare-nsh-base.py
mkdir -p .nsh/helper
go build -trimpath -o .nsh/helper/vandra ../../cmd/vandra
VANDRA_NATIVE_LISTEN=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print("127.0.0.1:" + str(s.getsockname()[1]))')
export VANDRA_NATIVE_LISTEN
VANDRA_NSH_TEST_HELPER="$PWD/.nsh/helper/vandra" cargo test --manifest-path ext/vandra-keychain/Cargo.toml isolated_node_restarts_and_reports_crashes -- --ignored
