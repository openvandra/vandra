.PHONY: check test test-handshake lint fmt layers private gen generated web relay-worker vandra linux windows-zip windows-app macos dmg ios android windows release

check: private layers generated lint test windows

test-handshake:
	pnpm install --frozen-lockfile
	VANDRA_TEST_REMOTE=1 python3 -I -c 'import json, subprocess, sys; need = {"TestFrameBoundDefaultClient", "TestFrameBoundRemote/member", "TestFrameBoundRemote/guest"}; passed = set(); p = subprocess.Popen(["go", "test", "-race", "-count=1", "-json", "-run", "^TestFrameBound", "./internal/app"], stdout=subprocess.PIPE, text=True); [([sys.stdout.write(ev["Output"])] if ev.get("Output") else None, passed.add(ev["Test"]) if ev.get("Test") in need and ev.get("Action") == "pass" else (sys.exit("test-handshake: " + ev["Test"] + " " + ev["Action"]) if ev.get("Test") in need and ev.get("Action") in ("fail", "skip") else None)) for line in p.stdout for ev in (json.loads(line),)]; rc = p.wait(); missing = sorted(need - passed); sys.exit(rc if rc else ("test-handshake: missing PASS for " + ", ".join(missing) if missing else 0))'

test:
	VANDRA_TEST_REMOTE=1 go test -race ./...
	go test -run '^$$' -bench '^BenchmarkBroker$$' -benchtime=100000x ./internal/app/internal/broker
	pnpm test

lint:
	go vet ./...
	golangci-lint run
	buf lint
	pnpm exec biome check .
	pnpm typecheck
	pnpm --filter @vandra/web check:grid
	node apps/web/scripts/check-private-errors.mjs

# fmt formats TypeScript, JSON and CSS and applies safe lint fixes.
fmt:
	pnpm exec biome check --write .

layers:
	go run ./scripts/checklayers

private:
	scripts/check-private.sh tree

gen:
	buf generate
	buf generate --template packages/app/buf.gen.yaml
	python3 -I scripts/normalize-proto-ts.py
	go run ./internal/app/internal/api/openapigen internal/app/internal/api/openapi.json

GENERATED := internal/apppb packages/app/src/gen internal/app/internal/api/openapi.json

# generated fails if staged generated code differs from the schema: on a
# clean checkout, as in CI, that is the committed code.
generated: gen
	@git diff --quiet -- $(GENERATED) && test -z "$$(git ls-files --others --exclude-standard -- $(GENERATED))" || { git status --short -- $(GENERATED); echo "generated code is stale or not staged: run make gen and git add it"; exit 1; }

# web builds the web client into internal/webui/dist.
web:
	pnpm --filter @vandra/web build

# relay-worker bundles the Cloudflare relay Worker into
# internal/cloudflare/dist, from which a Node deploys it.
relay-worker:
	pnpm --filter @vandra/relay-worker bundle

# BUILT stamps a build with its commit's time in unix seconds: of the
# Network's Nodes, the newest build updates the relay Worker, and none
# replaces a Worker from a newer one; a Node offers a release only when it
# is newer than its own build. A build without it counts as the oldest.
# VERSION names a release, as scripts/release.sh passes it; empty, a build
# reports its commit. Building by hand, pass them as make does:
#   go build -trimpath -tags webui,relayworker \
#     -ldflags "-s -w -X main.version=$V -X main.built=$(git log -1 --format=%ct)" ./cmd/vandra
BUILT ?= $(shell git log -1 --format=%ct 2>/dev/null)
VERSION ?=
# Builds carry no paths of the machine that built them, nor symbol tables.
GOBUILD = go build -trimpath -tags webui,relayworker -ldflags "-s -w -X main.version=$(VERSION) -X main.built=$(BUILT)"

# vandra builds the command with the web client and relay Worker embedded.
vandra: web relay-worker
	$(GOBUILD) -o bin/vandra ./cmd/vandra

# linux builds the command for Linux on amd64 and arm64, as
# bin/linux/vandra-linux-<arch>.tar.gz, each holding the one file vandra.
linux: web relay-worker
	@for arch in amd64 arm64; do \
	  dir=$$(mktemp -d) && \
	  CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GOBUILD) -o $$dir/vandra ./cmd/vandra && \
	  mkdir -p bin/linux && \
	  tar --no-mac-metadata -C $$dir -czf bin/linux/vandra-linux-$$arch.tar.gz --uid 0 --gid 0 --uname root --gname root vandra && \
	  rm -rf $$dir && echo "built bin/linux/vandra-linux-$$arch.tar.gz" || exit 1; \
	done

# windows-zip builds the Windows Nodes, each a zip of vandra.exe.
windows-zip: web relay-worker
	@for arch in amd64 arm64; do \
	  dir=$$(mktemp -d) && \
	  CGO_ENABLED=0 GOOS=windows GOARCH=$$arch $(GOBUILD) -o $$dir/vandra.exe ./cmd/vandra && \
	  mkdir -p bin/windows && rm -f bin/windows/vandra-windows-$$arch.zip && \
	  (cd $$dir && zip -q -X $(CURDIR)/bin/windows/vandra-windows-$$arch.zip vandra.exe) && \
	  rm -rf $$dir && echo "built bin/windows/vandra-windows-$$arch.zip" || exit 1; \
	done

# windows-app builds the Windows app: its installers and update zips, in
# bin/windows.
windows-app: web relay-worker
	VERSION=$(VERSION) BUILT=$(BUILT) scripts/build-windows.sh

# macos builds bin/Vandra.app, the macOS app that runs the Node.
macos:
	scripts/build-macos.sh

# dmg packs bin/Vandra.app into bin/Vandra.dmg, to install on another Mac.
dmg:
	scripts/package-macos.sh

# windows checks both Node architectures and type-checks Windows tests.
windows:
	GOOS=windows GOARCH=amd64 go build ./...
	GOOS=windows GOARCH=arm64 go build ./...
	GOOS=windows GOARCH=amd64 go vet ./...

# ios builds bin/Vandra-iOS-Simulator.app, the iOS shell for the Simulator.
ios:
	scripts/build-ios.sh

# android builds bin/Vandra.apk, the Android shell.
android:
	scripts/build-android.sh
