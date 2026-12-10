# Older releases of agents, each installed by its vendor's own installer
# into a throwaway home, for the agent update tests. Built and run by
# scripts/test-agent-update.sh; building needs the vendors' download hosts.
FROM golang:1.27-bookworm AS go
FROM node:24-bookworm-slim AS node

FROM debian:bookworm-slim
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends curl ca-certificates git procps >/dev/null \
	&& rm -rf /var/lib/apt/lists/*
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules/npm /usr/local/lib/node_modules/npm
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm
RUN useradd -m u && useradd -m m
# m's home holds pi's managed install alone, apart from u's pi by npm,
# which pi's installer would otherwise take over.
USER m
ENV HOME=/home/m PATH=/home/m/.local/bin:/usr/local/bin:/usr/bin:/bin
ARG PI_MANAGED=1.7.0
# pi's installer installs the release its installer API calls latest; it
# is pointed at one here that calls the release before latest, and sends
# every other request, for that release's files, on to pi's own.
RUN set -e; curl -fsSL https://pi.dev/install.sh -o /tmp/pi.sh; \
	PI_MANAGED="$PI_MANAGED" node -e 'require("node:http").createServer((q, s) => { \
		if (q.url === "/latest") { s.end(JSON.stringify({ schemaVersion: 1, version: process.env.PI_MANAGED })); return; } \
		s.writeHead(302, { location: "https://pi.dev/api/installer/releases" + q.url }).end(); \
	}).listen(8719, "127.0.0.1")' & server=$!; sleep 1; \
	PI_INSTALLER_API_BASE=http://127.0.0.1:8719 sh /tmp/pi.sh </dev/null >/dev/null; kill "$server"; rm /tmp/pi.sh; \
	pi --version | grep -F "$PI_MANAGED"; ls -la "$HOME/.local/bin" "$HOME/.pi/agent"
USER u
ENV HOME=/home/u PATH=/home/u/.local/bin:/usr/local/bin:/usr/bin:/bin
ARG CLAUDE=2.1.330
ARG CODEX=0.172.0
ARG PI=1.7.0
# Claude Code's native installer takes the release to install.
RUN curl -fsSL https://claude.ai/install.sh -o /tmp/claude.sh && bash /tmp/claude.sh "$CLAUDE" && rm /tmp/claude.sh
# Codex's standalone installer takes one with --release.
RUN curl -fsSL https://chatgpt.com/codex/install.sh -o /tmp/codex.sh \
	&& CODEX_NON_INTERACTIVE=1 sh /tmp/codex.sh --release "$CODEX" && rm /tmp/codex.sh
# Antigravity's installer installs only its newest release; its program is
# then replaced by the release before, from the vendor's bucket, as listed
# by the updater the installer reads.
RUN curl -fsSL https://antigravity.google/cli/install.sh -o /tmp/agy.sh && bash /tmp/agy.sh && rm /tmp/agy.sh
RUN set -e; base=https://antigravity-cli-auto-updater-974169037036.us-central1.run.app; \
	release=$(curl -fsSL "$base/releases" | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{const r=JSON.parse(s)[1];console.log(r.version+"-"+r.execution_id)})'); \
	case $(uname -m) in x86_64) dir=linux-x64 asset=cli_linux_x64 ;; *) dir=linux-arm asset=cli_linux_arm64 ;; esac; \
	mkdir /tmp/agy && curl -fsSL "https://storage.googleapis.com/antigravity-public/antigravity-cli/$release/$dir/$asset.tar.gz" | tar -xz -C /tmp/agy antigravity; \
	cp /tmp/agy/antigravity "$HOME/.local/bin/agy" && rm -r /tmp/agy
# The control: pi by npm, under the user prefix Vandra would choose.
RUN npm install --global --prefix "$HOME/.local" --ignore-scripts --no-fund --no-audit "@earendil-works/pi-coding-agent@$PI" >/dev/null
RUN claude --version && codex --version && agy --version && pi --version && ls -la "$HOME/.local/bin"
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/home/u/.local/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin CGO_ENABLED=0 GOFLAGS=-mod=readonly GOPROXY=off GOCACHE=/tmp/gocache
WORKDIR /src
