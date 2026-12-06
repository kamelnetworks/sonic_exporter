# SONiC 202611 is based on Debian trixie. Use the same distribution for the
# build stage and the runtime image so the exporter gets the current Go
# toolchain without introducing a different libc/runtime baseline.
FROM golang:1.27-trixie AS builder

WORKDIR /build

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=0.0.0
ARG GIT_HASH=unknown
RUN make build VERSION="${VERSION}" GIT_HASH="${GIT_HASH}"

FROM debian:trixie-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /opt/sonic_exporter

COPY --from=builder /build/target/sonic_exporter .
COPY cli/ /cli/

EXPOSE 9893
ENTRYPOINT ["./sonic_exporter"]
CMD []
