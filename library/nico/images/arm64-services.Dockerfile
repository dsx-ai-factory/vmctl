ARG BUILDPLATFORM
FROM --platform=$BUILDPLATFORM build-artifacts-container-cross-aarch64:latest AS cross

FROM debian:bookworm-slim AS runtime
COPY --from=cross /lib/aarch64-linux-gnu/libudev.so.1 /lib/aarch64-linux-gnu/libudev.so.1
COPY --from=cross /lib/aarch64-linux-gnu/libudev.so.1.7.5 /lib/aarch64-linux-gnu/libudev.so.1.7.5

FROM runtime AS dpu-agent
COPY target-arm64-local/aarch64-unknown-linux-gnu/release/forge-dpu-agent /opt/carbide/forge-dpu-agent
COPY nico-local-flint /usr/local/bin/flint
ENTRYPOINT ["/opt/carbide/forge-dpu-agent"]

FROM runtime AS dhcp-server
COPY target-arm64-local/aarch64-unknown-linux-gnu/release/forge-dhcp-server /opt/carbide/forge-dhcp-server
ENTRYPOINT ["/opt/carbide/forge-dhcp-server"]

FROM runtime AS dpf-runtime
RUN apt-get update \
    && apt-get install -y --no-install-recommends busybox ca-certificates iproute2 \
    && install -d -m 0755 /busybox \
    && ln -s /usr/bin/busybox /busybox/sh \
    && rm -rf /var/lib/apt/lists/*

FROM dpf-runtime AS fmds
COPY target-arm64-local/aarch64-unknown-linux-gnu/release/carbide-fmds /usr/bin/carbide-fmds
ENTRYPOINT ["/usr/bin/carbide-fmds"]
