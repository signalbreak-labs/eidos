# syntax=docker/dockerfile:1
#
# Eidos CI image: bundles the eidos generator, the Go toolchain, and GoReleaser
# in a single container so a CI job can turn an OpenAPI spec into a published
# Terraform provider end to end — generate the provider, build it, and release
# it — without installing anything on the runner.
#
# This image is for the eidos *generator* (the tool), not for generated
# providers. Generated providers are normal Go modules that GoReleaser
# cross-compiles into Terraform plugin binaries via their own generated
# .goreleaser.yml; this image supplies the tools (eidos + go + goreleaser) to
# drive that pipeline.
#
# Built and pushed to ghcr.io/signalbreak-labs/eidos by the Release workflow on
# every v* tag. Multi-arch (linux/amd64, linux/arm64) via buildx; the Go build
# step cross-compiles natively per platform, so it does not fall back to slow
# QEMU emulation for the compile.

# Both stages pin the same Go patch release as go.mod's toolchain line, by
# digest (the multi-arch index). Bump go.mod and both FROM lines together.

# --- builder: compile the eidos binary from source ---
FROM golang:1.26.12-bookworm@sha256:3b99e9aac875be108f84977411858dff8155b1ee26f154a4c025139f7b3353ff AS builder

# buildx sets TARGETOS/TARGETARCH per platform; Go cross-compiles natively, so a
# linux/arm64 image builds on an amd64 runner without emulating the Go toolchain.
# Do not give these a default: a default can take precedence over the value
# BuildKit supplies, which would put an amd64 binary in the arm64 image.
ARG TARGETOS
ARG TARGETARCH
# VERSION is the release tag (vX.Y.Z) passed via --build-arg by the Release
# workflow so `eidos --version` reports the release. Defaults to dev for local builds.
ARG VERSION=dev

WORKDIR /src
# Cache module downloads separately from the source copy for faster rebuilds.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/eidos ./cmd/eidos

# --- runtime: Go toolchain + GoReleaser + eidos ---
FROM golang:1.26.12-bookworm@sha256:3b99e9aac875be108f84977411858dff8155b1ee26f154a4c025139f7b3353ff AS runtime

# GoReleaser version is pinned to match the Release workflow's
# goreleaser-action version, so the image's goreleaser matches what eidos
# generates and what CI expects. Bump both together (see .github/workflows/release.yml).
ARG GORELEASER_VERSION=v2.17.0

# make: the generated GNUmakefile targets (build/lint/install/generate) call make.
# curl+ca-certificates: download the GoReleaser release archive.
# git is already present in the golang base image (GoReleaser needs a repo).
RUN apt-get update \
 && apt-get install -y --no-install-recommends make curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*

# Install the pinned GoReleaser release and verify it against the checksums
# below (from that release's checksums.txt). Update them with the version.
ARG TARGETARCH
ARG GORELEASER_SHA256_AMD64=dde10e2d5a13cef969c0eec00c74f359c0ac306d702b1bd291ad9337b4e54c1d
ARG GORELEASER_SHA256_ARM64=75f93fc0e25d10d8535ffd0e4abcf39d6784a2467ba453d479ae513729a9ebbf
RUN set -eu; \
    case "${TARGETARCH}" in \
      amd64) arch=x86_64; sum="${GORELEASER_SHA256_AMD64}" ;; \
      arm64) arch=arm64; sum="${GORELEASER_SHA256_ARM64}" ;; \
      *) echo "unsupported architecture: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o /tmp/goreleaser.tar.gz \
      "https://github.com/goreleaser/goreleaser/releases/download/${GORELEASER_VERSION}/goreleaser_Linux_${arch}.tar.gz"; \
    echo "${sum}  /tmp/goreleaser.tar.gz" | sha256sum -c -; \
    tar -xzf /tmp/goreleaser.tar.gz -C /usr/local/bin goreleaser; \
    rm /tmp/goreleaser.tar.gz

COPY --from=builder /out/eidos /usr/local/bin/eidos

# A clean workspace for generated output; mount/spec your own at run time.
WORKDIR /workspace
# No ENTRYPOINT: this image is meant to run as a GitHub Actions `container:`,
# where the runner overrides the command to keep the container alive and execs
# each `run:` step inside it. An exec-form ENTRYPOINT would wrap that override as
# args to eidos and break the job. Invoke eidos explicitly on PATH, e.g.
# `docker run ghcr.io/signalbreak-labs/eidos eidos generate ...`.
CMD ["eidos", "--help"]