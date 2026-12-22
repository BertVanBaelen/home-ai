# syntax=docker/dockerfile:1
# Home AI add-on image for amd64 and arm64. Build it from the repository root:
#   docker build -f home-ai/Dockerfile .
# The gateway is cross-compiled. llama-server builds for the target architecture.
# The base images are pinned by digest (the multi-arch index);
# Dependabot's docker ecosystem keeps them current.

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS server
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
# The gateway uses the standard library only, so there is no module to download first.
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/home-ai ./cmd/home-ai

FROM alpine:3@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS runtime-build
RUN apk add --no-cache build-base cmake git linux-headers
# llama.cpp v1.2.0. No weights, web UI or network model loader in the image.
ADD https://github.com/ggml-org/llama.cpp.git#7b923e60af99239b876f33c192b736623ab573cf /llama
WORKDIR /llama
RUN cmake -S . -B build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
    -DGGML_NATIVE=OFF -DGGML_OPENMP=OFF -DLLAMA_OPENSSL=OFF -DLLAMA_BUILD_UI=OFF \
    -DLLAMA_USE_PREBUILT_UI=OFF -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF \
    && cmake --build build --target llama-server -j 2 && strip build/bin/llama-server

FROM alpine:3@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
ARG VERSION=dev
# ca-certificates: https to the provider. tzdata: the daily cap starts a new day at local midnight.
RUN apk add --no-cache ca-certificates tzdata libstdc++
COPY --from=runtime-build /llama/build/bin/llama-server /usr/local/bin/llama-server
COPY --from=runtime-build /llama/LICENSE /usr/share/licenses/llama.cpp/LICENSE
RUN llama-server --version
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
