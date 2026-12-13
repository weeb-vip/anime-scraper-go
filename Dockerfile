FROM golang:1.25 AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /app/anime-scraper ./cmd/main.go

# Chromium for the browser fetcher. Alpine's, like the Node image, at the
# same path, so PUPPETEER_EXECUTABLE_PATH in the existing ConfigMap works.
FROM alpine:3.22

RUN apk add --no-cache tini ca-certificates tzdata chromium udev ttf-freefont ttf-opensans

WORKDIR /usr/src/app
COPY --from=builder /app/anime-scraper /usr/local/bin/anime-scraper

ARG VERSION
ENV VERSION=$VERSION
ENV PUPPETEER_EXECUTABLE_PATH=/usr/bin/chromium-browser

ENTRYPOINT ["/sbin/tini", "--", "anime-scraper"]
CMD ["--help"]
