FROM golang:1.23-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG SERVICE
RUN CGO_ENABLED=0 go build -trimpath -o /bin/app ./cmd/${SERVICE}

FROM alpine:3.22
RUN adduser -D app
COPY --from=builder /bin/app /bin/app
USER app
EXPOSE 8080
ENTRYPOINT ["/bin/app"]
