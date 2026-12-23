# syntax=docker/dockerfile:1

# ---- build stage -------------------------------------------------------
# norma (the agent SDK) requires Go 1.26.3, so the toolchain floor is fixed.
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src

# Dependencies first: this layer is cached unless go.mod/go.sum change.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# CGO is off: modernc.org/sqlite is pure Go, so the binary is static and the
# runtime image needs no libc.
ENV CGO_ENABLED=0
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/destiny-agent ./cmd/destiny-agent

# ---- runtime stage -----------------------------------------------------
FROM debian:bookworm-slim
ARG TARGETARCH=amd64

# The agent shells out to CTF tooling (bash, curl, python, nmap, jq, base64,
# xxd, strings, file, git, socat...). A run without these cannot solve
# anything, so they are part of the image, not an optional extra.
RUN apt-get -o Acquire::Retries=5 update && apt-get -o Acquire::Retries=5 install -y --no-install-recommends \
        ca-certificates \
        bash \
        coreutils \
        curl \
        wget \
        jq \
        python3 \
        python3-pip \
        python3-requests \
        git \
        nmap \
        netcat-openbsd \
        socat \
        openssl \
        xxd \
        file \
        binutils \
        procps \
        dnsutils \
        iproute2 \
        unzip \
        vim-tiny \
        less \
    && curl -fsSL --retry 5 --retry-all-errors --connect-timeout 20 https://github.com/ffuf/ffuf/releases/download/v2.1.0/ffuf_2.1.0_linux_${TARGETARCH}.tar.gz \
        | tar -xz -C /usr/local/bin ffuf \
    && rm -rf /var/lib/apt/lists/*

COPY --from=build /out/destiny-agent /usr/local/bin/destiny-agent
COPY docker/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

# The benchmark injects BENCHMARK_TOKEN / BENCHMARK_BASE_URL at run time.
# Everything mutable lives under /work, which the entrypoint creates.
WORKDIR /work
VOLUME ["/work"]

# No HEALTHCHECK: the process is a batch job that solves challenges and exits.
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
