FROM golang:1.26 AS build
WORKDIR /source
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/meta ./cmd/meta

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/meta /meta
EXPOSE 8005
ENTRYPOINT ["/meta"]
