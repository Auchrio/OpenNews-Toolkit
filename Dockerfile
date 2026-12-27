# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/onkit ./cmd/onkit

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/onkit /usr/local/bin/onkit
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["onkit"]
CMD ["serve", "/source", "--mode", "proxy", "--addr", ":8080", "--encrypt-manifest", "--key-env", "OPENNEWS_SOURCE_KEY"]
