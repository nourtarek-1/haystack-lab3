# Stage 1: build the binary
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -o /frontend .

# Stage 2: small runtime image
FROM alpine:3.20
COPY --from=build /frontend /frontend
EXPOSE 8080
CMD ["/frontend"]