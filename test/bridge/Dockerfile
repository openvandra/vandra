# Runs model bridge tests against the real Claude Code and Codex, with fake
# model APIs served by the tests and throwaway homes. Built and run by
# scripts/test-bridge-engines.sh.
FROM golang:1.27-bookworm AS go

FROM node:24-bookworm-slim
ARG CODEX_VERSION=0.163.0
ARG CLAUDE_VERSION=2.1.318
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends procps ca-certificates >/dev/null \
	&& rm -rf /var/lib/apt/lists/*
RUN npm install -g "@openai/codex@${CODEX_VERSION}" "@anthropic-ai/claude-code@${CLAUDE_VERSION}" \
	&& codex --version && test "$(claude --version)" = "${CLAUDE_VERSION} (Claude Code)"
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH CGO_ENABLED=0 GOFLAGS=-mod=readonly GOPROXY=off GOCACHE=/tmp/gocache
WORKDIR /src
