FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine3.24@sha256:f473c015711368d851c672cbbffac9492ca04923772cac4ca142e41a1c18f183 AS gosu-builder

ARG TARGETARCH
ARG TARGETOS

# MariaDB's gosu 1.19 binary was built with vulnerable Go 1.24.6. Rebuild the
# same audited commit with the project's patched Go toolchain.
RUN CGO_ENABLED=0 GOARCH=$TARGETARCH GOOS=$TARGETOS \
    go install -ldflags="-s -w" \
    github.com/tianon/gosu@6456aaa0f3c854d199d0f037f068eb97515b7513

FROM mariadb:11@sha256:efb4959ef2c835cd735dbc388eb9ad6aab0c78dd64febcd51bc17481111890c4

# The base image ships openssl 3.0.13-0ubuntu3.11; Trivy flags
# CVE-2026-84782 (HIGH), apt 2.8.3 CVE-2026-109518 (HIGH), glibc
# 2.39-0ubuntu8.7 CVE-2026-136270 (HIGH), and shadow 4.13+dfsg1-4ubuntu3.2
# CVE-2026-150246 (HIGH). Pull the
# security-pocket fixes while keeping the digest-pinned MariaDB layers for
# everything else.
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        libssl3t64=3.0.13-0ubuntu3.18 \
        openssl=3.0.13-0ubuntu3.18 \
        apt=2.8.4ubuntu0.1 \
        libapt-pkg6.0t64=2.8.4ubuntu0.1 \
        libc6=2.39-0ubuntu8.14 \
        libc-bin=2.39-0ubuntu8.14 \
        login=1:4.13+dfsg1-4ubuntu3.4 \
        passwd=1:4.13+dfsg1-4ubuntu3.4 \
    && rm -rf /var/lib/apt/lists/*

COPY --from=gosu-builder --chmod=0755 /go/bin/gosu /usr/local/bin/gosu
