# syntax=docker/dockerfile:1
FROM golang:1.23-alpine AS builder

WORKDIR /workspace

COPY go.mod go.sum* ./
RUN if [ -f go.sum ]; then go mod download; fi

COPY cmd/ cmd/
COPY api/ api/
COPY internal/ internal/

RUN if [ ! -f go.sum ]; then go mod tidy; fi &&     CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/manager ./cmd/main.go

FROM gcr.io/distroless/static:nonroot
WORKDIR /
COPY --from=builder /out/manager /manager
USER 65532:65532
ENTRYPOINT ["/manager"]
