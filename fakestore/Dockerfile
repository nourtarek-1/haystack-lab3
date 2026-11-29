# Stage 1: build the binary
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN go build -o /fakestore .

# Stage 2: small runtime image
FROM alpine:3.20
COPY --from=build /fakestore /fakestore
EXPOSE 8080
CMD ["/fakestore"]