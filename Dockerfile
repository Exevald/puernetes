FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /puerbot ./cmd/puerbot

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata && addgroup -S puerbot && adduser -S -G puerbot puerbot
COPY --from=build /puerbot /usr/local/bin/puerbot
USER puerbot
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/puerbot"]
CMD ["serve"]
