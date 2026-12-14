FROM golang:1.23-alpine AS builder

ARG GOPROXY=https://mirrors.tencent.com/go,direct

WORKDIR /src

COPY go.mod go.sum* ./
RUN go env -w GOPROXY=${GOPROXY} && go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/songkey .

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S songkey && adduser -S -G songkey songkey

WORKDIR /app
COPY --from=builder /out/songkey /app/songkey

USER songkey
EXPOSE 8888

ENTRYPOINT ["/app/songkey"]
