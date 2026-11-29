# Runs the agy agent's tests against a real agy, with a fake Gemini API and
# a throwaway home. Built and run by scripts/test-agy.sh.
FROM golang:1.27-bookworm AS go

FROM debian:bookworm-slim
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends curl ca-certificates git procps >/dev/null \
	&& rm -rf /var/lib/apt/lists/*
RUN curl -fsSL https://antigravity.google/cli/install.sh -o /tmp/install.sh \
	&& bash /tmp/install.sh --dir /usr/local/bin && rm /tmp/install.sh && agy --version
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH CGO_ENABLED=0 GOFLAGS=-mod=readonly GOPROXY=off GOCACHE=/tmp/gocache
WORKDIR /src
