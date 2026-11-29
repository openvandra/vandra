# Runs the Codex adapter's tests against a real Codex, with a fake model and
# a throwaway CODEX_HOME. Built and run by scripts/test-codex.sh.
FROM golang:1.27-bookworm AS go

FROM node:24-bookworm-slim
ARG CODEX_VERSION=0.163.0
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends procps ca-certificates git >/dev/null \
	&& rm -rf /var/lib/apt/lists/*
RUN npm install -g "@openai/codex@${CODEX_VERSION}" && codex --version
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH CGO_ENABLED=0 GOFLAGS=-mod=readonly GOPROXY=off GOCACHE=/tmp/gocache
WORKDIR /src
