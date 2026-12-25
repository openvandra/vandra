# syntax=docker/dockerfile:1
# Runs `vandra relay` as a static binary under a non-root user.
# Build from the repository root:
#   docker build -f deploy/relay/Dockerfile -t vandra-relay .
FROM golang:1.27-bookworm AS build
ARG VERSION=""
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
COPY proto proto
COPY apps/windows/relaunch apps/windows/relaunch
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=${VERSION}" -o /vandra ./cmd/vandra \
	&& mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /vandra /usr/local/bin/vandra
COPY --from=build --chown=nonroot:nonroot /data /data
EXPOSE 8443 3478/udp
ENTRYPOINT ["vandra", "relay"]
CMD ["--listen", ":8443", "--key-file", "/data/relay-key.json"]
