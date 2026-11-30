# Dockerfile for the photo store.
# It is built in two stages: the first compiles the Go program, and the second
# keeps only the compiled program, so the final image stays small.

# Stage 1: build the server.
FROM golang:1.24-alpine AS build

WORKDIR /src

# Download the dependencies first. Docker reuses this layer when only the code changes.
COPY go.mod ./
RUN go mod download

# Copy the source code and build it.
COPY . .

# CGO_ENABLED=0 builds a fully static program, so the runtime image needs no extra libraries.
# This will need to change if the image library later requires cgo.
RUN CGO_ENABLED=0 GOOS=linux go build -o /out/store ./cmd/store

# Stage 2: the runtime image. It contains only the program and a small base system.
FROM alpine:3.20

# Keep the volume file in /data, so it lives on a volume that survives container restarts.
WORKDIR /app
COPY --from=build /out/store /app/store

# Defaults. The Compose file can override these.
ENV VOLUME_PATH=/data/vol_1.dat
ENV LISTEN_ADDR=:8080

VOLUME ["/data"]
EXPOSE 8080

ENTRYPOINT ["/app/store"]