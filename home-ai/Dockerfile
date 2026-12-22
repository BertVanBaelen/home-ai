# syntax=docker/dockerfile:1
# Home AI add-on image for amd64 and arm64. Build it from the repository root:
#   docker build -f home-ai/Dockerfile .
# Only the Go gateway is built here. The optional engine has a separate release.
# The base images are pinned by digest (the multi-arch index);
# Dependabot's docker ecosystem keeps them current.

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS server
ARG TARGETOS TARGETARCH
ARG VERSION=dev
ARG ENGINE_PUBLIC_KEY
WORKDIR /src
# The gateway uses the standard library only, so there is no module to download first.
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION} -X github.com/BertVanBaelen/home-ai/internal/gateway.enginePublicKey=${ENGINE_PUBLIC_KEY}" \
    -o /out/home-ai ./cmd/home-ai

FROM alpine:3@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
ARG VERSION=dev
# ca-certificates: https to the provider. tzdata: the daily cap starts a new day at local midnight.
RUN apk add --no-cache ca-certificates tzdata libstdc++ libgcc
COPY --from=server /out/home-ai /usr/local/bin/home-ai

ENV TZ=Europe/Brussels
EXPOSE 8099
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["/usr/local/bin/home-ai", "healthcheck"]

LABEL org.opencontainers.image.title="Home AI" \
      org.opencontainers.image.description="Project-based AI gateway for Home Assistant with cloud and local models" \
      org.opencontainers.image.source="https://github.com/BertVanBaelen/home-ai" \
      org.opencontainers.image.version="${VERSION}" \
      io.hass.type="addon" \
      io.hass.version="${VERSION}"

ENTRYPOINT ["/usr/local/bin/home-ai"]
CMD ["serve"]
