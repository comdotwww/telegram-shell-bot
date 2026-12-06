FROM golang:1.21-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/telegram-shell-bot .

FROM alpine:3.19
RUN apk add --no-cache bash ca-certificates font-noto-cjk \
    && adduser -D shellbot
COPY --from=builder /out/telegram-shell-bot /usr/local/bin/telegram-shell-bot
USER shellbot
WORKDIR /home/shellbot
ENV WORKDIR=/home/shellbot
ENTRYPOINT ["telegram-shell-bot"]
