# syntax=docker/dockerfile:1
# Build requires the release binaries (make linux) in the build context.
ARG VERSION=dev
FROM gcr.io/distroless/static:nonroot
ARG TARGETARCH
ARG VERSION
# chmod: upload/download-artifact round-trip drops the exec bit
COPY --chmod=755 bin/discovery-probe-linux-${TARGETARCH} /discovery-probe
LABEL org.opencontainers.image.source="https://github.com/Wu-Wu/talos-extra" \
      org.opencontainers.image.description="Probe CLI for Talos Discovery Service" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.licenses="MIT"
USER 65532:65532
ENTRYPOINT ["/discovery-probe"]
