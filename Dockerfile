FROM golang:1.24 AS build
WORKDIR /src
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/alert-chatops-bridge ./cmd/alert-chatops-bridge

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/alert-chatops-bridge /alert-chatops-bridge
USER 65534:65534
EXPOSE 9094
ENTRYPOINT ["/alert-chatops-bridge"]
# Mount your config at /config.json and set "listen": ":9094" in it,
# otherwise the default 127.0.0.1:9094 is unreachable from outside the container.
CMD ["serve", "-config", "/config.json"]
