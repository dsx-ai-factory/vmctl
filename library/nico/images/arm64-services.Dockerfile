ARG BUILDPLATFORM
FROM --platform=$BUILDPLATFORM build-artifacts-container-cross-aarch64:latest AS cross

FROM debian:bookworm-slim AS runtime
COPY --from=cross /lib/aarch64-linux-gnu/libudev.so.1 /lib/aarch64-linux-gnu/libudev.so.1
COPY --from=cross /lib/aarch64-linux-gnu/libudev.so.1.7.5 /lib/aarch64-linux-gnu/libudev.so.1.7.5

# Install unmodified, checksum-pinned MFT, matching the DPU kernel package.
FROM ubuntu:24.04 AS mft-runtime
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl kmod libstdc++6 libudev1 && \
    curl --fail --silent --show-error --location --retry 3 \
      https://linux.mellanox.com/public/repo/doca/3.2.3/ubuntu24.04/arm64-sbsa/mft_4.34.1-25_arm64.deb \
      --output /tmp/mft.deb && \
    echo '5a42f6e47957c2c80b4c08b0087da2aa088d958d1a72eda1fb29275d979f8afe  /tmp/mft.deb' | sha256sum --check --status && \
    dpkg -i /tmp/mft.deb && \
    flint -v && rm -f /tmp/mft.deb && rm -rf /var/lib/apt/lists/*
FROM mft-runtime AS dpu-agent
COPY target-arm64-local/aarch64-unknown-linux-gnu/release/forge-dpu-agent /opt/carbide/forge-dpu-agent
ENTRYPOINT ["/opt/carbide/forge-dpu-agent"]

FROM runtime AS dhcp-server
COPY target-arm64-local/aarch64-unknown-linux-gnu/release/forge-dhcp-server /opt/carbide/forge-dhcp-server
ENTRYPOINT ["/opt/carbide/forge-dhcp-server"]
