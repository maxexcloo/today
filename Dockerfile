# syntax=docker/dockerfile:1
FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY static static
COPY templates templates
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /today .

FROM scratch

COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /today /today
COPY LICENSE /
USER 568:568
EXPOSE 8080
ENTRYPOINT ["/today"]
