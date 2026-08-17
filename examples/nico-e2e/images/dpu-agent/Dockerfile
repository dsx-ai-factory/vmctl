ARG NICO_RUNTIME_IMAGE=debian:12-slim
ARG NICO_CORE_IMAGE=scratch

FROM ${NICO_CORE_IMAGE} AS core
FROM ${NICO_RUNTIME_IMAGE}

ARG NICO_GIT_REVISION
LABEL org.opencontainers.image.title="NICo DPU agent for the vm QEMU lab"
LABEL org.opencontainers.image.revision="${NICO_GIT_REVISION}"
LABEL org.opencontainers.image.description="Unmodified pinned forge-dpu-agent; QEMU simulates only its NVUE/HBN target"

COPY --from=core /opt/carbide/forge-dpu-agent /opt/carbide/forge-dpu-agent
ENTRYPOINT ["/opt/carbide/forge-dpu-agent"]
