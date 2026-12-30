# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ENV CGO_ENABLED=0
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

FROM scratch AS binaries
COPY --from=build /out/ /

FROM docker:29-cli AS dockercli

FROM alpine:3.23 AS base
RUN apk add --no-cache ca-certificates \
    && addgroup -g 10001 pilot && adduser -D -H -u 10001 -G pilot pilot \
    && mkdir -p /var/lib/forgepilot /run/forgepilot /etc/forgepilot /run/secrets/forgepilot \
    && chown 10001:10001 /var/lib/forgepilot /run/forgepilot \
    && chmod 0700 /var/lib/forgepilot /run/forgepilot
ENV HOME=/tmp
USER 10001:10001

FROM base AS runner
COPY --from=dockercli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=build /out/forgepilot-runner /usr/local/bin/forgepilot-runner
HEALTHCHECK --start-period=15s --interval=15s --timeout=10s --retries=3 \
   CMD ["forgepilot-runner","-healthcheck"]
ENTRYPOINT ["forgepilot-runner"]

# Default image has no Docker client and requires no access to the daemon.
FROM base AS server
USER root
RUN apk add --no-cache flock
USER 10001:10001
COPY --from=build /out/forgepilot /usr/local/bin/forgepilot
EXPOSE 8080
HEALTHCHECK --start-period=10s --interval=15s --timeout=6s --retries=3 \
   CMD ["forgepilot","-healthcheck"]
ENTRYPOINT ["forgepilot"]
CMD ["-listen",":8080","-data","/var/lib/forgepilot"]
