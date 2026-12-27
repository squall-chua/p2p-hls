# Signaling server image. Nodes run on users' own machines, not in this image.
FROM golang:1.26.12 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /signal-server ./cmd/signal-server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /signal-server /signal-server
EXPOSE 8080
ENTRYPOINT ["/signal-server"]
