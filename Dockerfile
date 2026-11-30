# syntax=docker/dockerfile:1.7

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src

ARG TARGETOS TARGETARCH
ARG VERSION=dev COMMIT=unknown BUILD_TIME=unknown
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=$GOPROXY GOTOOLCHAIN=local

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    if [ "$GOPROXY" = "direct" ]; then apk add --no-cache git; fi && \
    go mod download

COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath \
      -ldflags "-s -w \
        -X github.com/susaluj/wardrobe/internal/version.Version=$VERSION \
        -X github.com/susaluj/wardrobe/internal/version.Commit=$COMMIT \
        -X github.com/susaluj/wardrobe/internal/version.BuildTime=$BUILD_TIME" \
      -o /out/wardrobe ./cmd/wardrobe

RUN mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot

LABEL org.opencontainers.image.title="wardrobe" \
      org.opencontainers.image.description="Household clothes inventory" \
      org.opencontainers.image.source="https://github.com/susaluj/wardrobe"

COPY --from=build /out/wardrobe /wardrobe
COPY --from=build --chown=nonroot:nonroot /out/data /data

ENV WARDROBE_ADDR=0.0.0.0:8080 \
    WARDROBE_DATA_DIR=/data

VOLUME ["/data"]
EXPOSE 8080
USER nonroot:nonroot

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD ["/wardrobe", "healthcheck"]

ENTRYPOINT ["/wardrobe"]
