# syntax=docker/dockerfile:1
ARG GO_VERSION=1.25
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -o /out/homeyctl . \
    && mkdir -p /data/homeyctl /runtime-tmp && chmod 1777 /runtime-tmp

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/homeyctl /usr/local/bin/homeyctl
COPY --from=build --chown=65532:65532 /data /data
COPY --from=build /runtime-tmp /tmp
ENV XDG_CONFIG_HOME=/data HOMEYCTL_NO_UPDATE_CHECK=1
USER 65532:65532
WORKDIR /data
ENTRYPOINT ["/usr/local/bin/homeyctl"]
CMD ["--help"]
