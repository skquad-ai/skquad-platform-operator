# Build the manager binary.
#
# --platform=$BUILDPLATFORM keeps this stage on the runner's own
# architecture. Without it buildx runs the whole stage under the target
# platform, so a linux/arm64 image is produced by emulating an arm64
# machine and compiling Go on it -- which is what made the v0.1.0 release
# build take twenty minutes. GOARCH below already cross-compiles, and
# CGO_ENABLED=0 means no cross-toolchain is needed, so the emulation was
# buying nothing.
FROM --platform=$BUILDPLATFORM golang:1.27 AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /workspace
# Ahead of the source, so editing a .go file does not re-download the module
# cache.
COPY go.mod go.mod
COPY go.sum go.sum
RUN go mod download

COPY cmd/main.go cmd/main.go
COPY api/ api/
COPY internal/ internal/

RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -o manager cmd/main.go

FROM gcr.io/distroless/static:nonroot
WORKDIR /
COPY --from=builder /workspace/manager .
USER 65532:65532

ENTRYPOINT ["/manager"]
