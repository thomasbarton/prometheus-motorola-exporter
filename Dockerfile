# The builder runs on the build machine's own platform and cross-compiles
# for the target, so multi-platform builds need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine3.24 AS builder
ARG TARGETOS TARGETARCH

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .
# CI passes the image tag, commit and branch; they show in --version, the
# startup log line and moto_exporter_build_info. Left empty, the version is dev.
ARG VERSION REVISION BRANCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags="-w -s \
        -X github.com/prometheus/common/version.Version=${VERSION} \
        -X github.com/prometheus/common/version.Revision=${REVISION} \
        -X github.com/prometheus/common/version.Branch=${BRANCH}" \
      ./cmd/prometheus-moto-exporter

FROM alpine:3.25
COPY --from=builder /app/prometheus-moto-exporter /go/bin/prometheus-moto-exporter

USER 65534:65534
EXPOSE 9731
ENTRYPOINT ["/go/bin/prometheus-moto-exporter", "--bind", "0.0.0.0:9731"]
