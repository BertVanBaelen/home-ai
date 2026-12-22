# syntax=docker/dockerfile:1
# Native builds only. Use the same musl/libstdc++ ABI as the add-on.
FROM alpine:3@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS build
RUN apk add --no-cache build-base cmake git linux-headers
# llama.cpp v1.2.0
ADD https://github.com/ggml-org/llama.cpp.git#7b923e60af99239b876f33c192b736623ab573cf /llama
WORKDIR /llama
RUN cmake -S . -B build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
    -DGGML_NATIVE=OFF -DGGML_OPENMP=OFF -DGGML_SSE42=OFF -DGGML_AVX=OFF \
    -DGGML_AVX2=OFF -DGGML_FMA=OFF -DGGML_F16C=OFF -DGGML_BMI2=OFF \
    -DLLAMA_BUILD_IS_DEV=OFF -DLLAMA_OPENSSL=OFF -DLLAMA_BUILD_UI=OFF \
    -DLLAMA_USE_PREBUILT_UI=OFF -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_EXAMPLES=OFF \
    && cmake --build build --target llama-server -j 2 && strip build/bin/llama-server \
    && cat LICENSE licenses/LICENSE-* vendor/cpp-httplib/LICENSE vendor/hash/*/LICENSE* vendor/wuffs/LICENSE > /LICENSE.txt

FROM alpine:3@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS smoke
RUN apk add --no-cache libstdc++ libgcc
COPY --from=build /llama/build/bin/llama-server /out/llama-server
COPY --from=build /LICENSE.txt /out/LICENSE.txt
RUN --network=none /out/llama-server --version > /out/version.txt 2>&1 && cat /out/version.txt

FROM scratch
COPY --from=smoke /out/ /
