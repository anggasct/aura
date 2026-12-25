FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/aura-relay ./cmd/aura-relay
COPY internal/platform/configkit ./internal/platform/configkit
COPY internal/platform/fault ./internal/platform/fault
COPY internal/platform/logging ./internal/platform/logging
COPY internal/platform/pushfcm ./internal/platform/pushfcm
COPY internal/platform/relayproto ./internal/platform/relayproto
COPY internal/platform/relayserver ./internal/platform/relayserver
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/aura-relay ./cmd/aura-relay

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/aura-relay /usr/local/bin/aura-relay
USER nonroot:nonroot
EXPOSE 8443
ENTRYPOINT ["/usr/local/bin/aura-relay"]
