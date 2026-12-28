FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod *.go ./
COPY painel ./painel
RUN go test ./... && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /auxiliares . && mkdir /dados

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /auxiliares /auxiliares
COPY --from=build --chown=65534:65534 /dados /dados
USER 65534:65534
EXPOSE 8080
VOLUME /dados
HEALTHCHECK --interval=1m --timeout=6s --start-period=10s CMD ["/auxiliares", "saude"]
ENTRYPOINT ["/auxiliares"]
