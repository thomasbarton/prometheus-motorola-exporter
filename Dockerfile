# The builder runs on the build machine's own platform and cross-compiles
# for the target, so multi-platform builds need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine3.24 AS builder
ARG TARGETOS TARGETARCH

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -ldflags="-w -s" ./cmd/prometheus-moto-exporter

FROM alpine:3.25
COPY --from=builder /app/prometheus-moto-exporter /go/bin/prometheus-moto-exporter

USER 65534:65534
EXPOSE 9731
ENTRYPOINT ["/go/bin/prometheus-moto-exporter", "--bind", "0.0.0.0:9731"]
