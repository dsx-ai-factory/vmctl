ARG NICO_RUNTIME_IMAGE=debian:12-slim
ARG NICO_CORE_IMAGE=scratch

FROM ${NICO_CORE_IMAGE} AS core

FROM ${NICO_RUNTIME_IMAGE}
ARG NICO_GIT_REVISION=unknown
LABEL org.opencontainers.image.revision=${NICO_GIT_REVISION}

COPY --from=core /opt/carbide/forge-dhcp-server /opt/carbide/forge-dhcp-server

ENTRYPOINT ["/opt/carbide/forge-dhcp-server"]
