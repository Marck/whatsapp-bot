FROM --platform=$BUILDPLATFORM docker.io/library/golang:1.27.5 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
# -p 2 limits memory use, so the build also works on a server with 2 GB.
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -p 2 -trimpath -ldflags="-s -w" -o /out/whatsapp-bot . \
    && mkdir /out/data

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/whatsapp-bot /whatsapp-bot
# Owned by the bot user, so a new named volume is writable for it.
COPY --from=build --chown=65532:65532 /out/data /data
ENV DATA_DIR=/data
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=1m --timeout=10s --start-period=2m CMD ["/whatsapp-bot", "healthcheck"]
ENTRYPOINT ["/whatsapp-bot"]
