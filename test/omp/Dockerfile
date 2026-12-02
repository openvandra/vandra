# Runs the omp agent's tests against a real omp, with a fake model and
# a throwaway home. Built and run by scripts/test-omp.sh.
FROM golang:1.27-bookworm AS go

FROM debian:bookworm-slim
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends curl ca-certificates git procps >/dev/null \
	&& rm -rf /var/lib/apt/lists/*
RUN curl -fsSL https://omp.sh/install -o /tmp/install.sh \
	&& PI_INSTALL_DIR=/usr/local/bin sh /tmp/install.sh --binary && rm /tmp/install.sh && omp --version
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH CGO_ENABLED=0 GOFLAGS=-mod=readonly GOPROXY=off GOCACHE=/tmp/gocache
WORKDIR /src
