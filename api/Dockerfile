# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY migrations ./migrations
COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/codypaste-api ./cmd/server

FROM gcr.io/distroless/static:nonroot
ENV LISTEN_ADDR=0.0.0.0:8080
USER nonroot:nonroot
EXPOSE 8080

COPY --from=builder /out/codypaste-api /codypaste-api

ENTRYPOINT ["/codypaste-api"]

