FROM golang:1.27-trixie AS builder
WORKDIR /build

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /arbetern . \
 && CGO_ENABLED=0 go build -ldflags="-s -w" -o /arbetern-migrate ./cmd/arbetern-migrate

FROM gcr.io/distroless/static:nonroot

WORKDIR /app

COPY --from=builder /arbetern /app/arbetern
COPY --from=builder /arbetern-migrate /app/arbetern-migrate

ENTRYPOINT ["/app/arbetern"]
