# Runs the pi adapter's tests against a real pi, with a fake model and a
# throwaway agent directory. Built and run by scripts/test-pi.sh.
FROM golang:1.27-bookworm AS go

FROM node:24-bookworm-slim
ARG PI_VERSION=1.6.0
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends procps ca-certificates git >/dev/null \
	&& rm -rf /var/lib/apt/lists/*
RUN npm install -g "@earendil-works/pi-coding-agent@${PI_VERSION}" && pi --version
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH CGO_ENABLED=0 GOFLAGS=-mod=readonly GOPROXY=off GOCACHE=/tmp/gocache
WORKDIR /src
