# Stage 1: build the binary
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -o /directory ./cmd/directory

# Stage 2: small runtime image
FROM alpine:3.20
COPY --from=build /directory /directory
EXPOSE 8081
CMD ["/directory"]
