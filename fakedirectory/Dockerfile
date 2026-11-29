# Stage 1: build the binary
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN go build -o /fakedirectory .

# Stage 2: small runtime image
FROM alpine:3.20
COPY --from=build /fakedirectory /fakedirectory
EXPOSE 8081
CMD ["/fakedirectory"]
