FROM golang:1.22.10-alpine3.20 AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY backend/ ./backend/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/betpredictor ./backend/cmd/betpredictor

FROM alpine:3.20.3
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=build /out/betpredictor /app/betpredictor
COPY migrations /app/migrations
COPY frontend /app/frontend
EXPOSE 8080
USER 65532:65532
ENTRYPOINT ["/app/betpredictor"]
CMD ["serve"]
