FROM docker.io/library/golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /api ./cmd/api

FROM docker.io/library/alpine:3.24
# ffmpeg converts uploads (images → WebP, videos → H.264 MP4). iPhone HEIC photos need 8.1 or newer.
RUN apk add --no-cache ffmpeg ca-certificates tzdata && adduser -D -u 10001 app
COPY --from=build /api /usr/local/bin/api
USER app
EXPOSE 8080 9091
HEALTHCHECK --interval=15s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/health || exit 1
ENTRYPOINT ["api"]
