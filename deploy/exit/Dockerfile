# syntax=docker/dockerfile:1
FROM golang:1.27-bookworm AS build
ARG VERSION=""
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
COPY proto proto
COPY apps/windows/relaunch apps/windows/relaunch
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=${VERSION}" -o /vandra ./cmd/vandra

FROM node:24-bookworm-slim
ARG COMMIT=unknown
LABEL vandra.commit=$COMMIT
ARG CODEX_VERSION=0.163.0
ARG CLAUDE_VERSION=2.1.318
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends ca-certificates tini \
    && rm -rf /var/lib/apt/lists/* \
    && npm install -g "@openai/codex@${CODEX_VERSION}" "@anthropic-ai/claude-code@${CLAUDE_VERSION}" \
    && codex --version && test "$(claude --version)" = "${CLAUDE_VERSION} (Claude Code)" \
    && useradd --create-home --uid 1001 --shell /bin/sh vandra
COPY --from=build /vandra /usr/local/bin/vandra
# The image's Claude Code configuration is the Exit's own: its session records
# may go to RAM. Never set it where the configuration may be a person's.
ENV HOME=/home/vandra CODEX_HOME=/home/vandra/exit-codex VANDRA_EXIT_DEDICATED_CONFIG=1 DISABLE_AUTOUPDATER=1 CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1
USER vandra
WORKDIR /home/vandra
VOLUME /home/vandra
EXPOSE 7879
ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["vandra", "exit", "--listen", "0.0.0.0:7879", "--ram-dir", "/run/vandra-exit"]
