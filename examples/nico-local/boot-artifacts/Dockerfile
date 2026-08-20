ARG ARTIFACT_BASE_IMAGE=localhost:5000/nico/nvmetal-carbide:dns-bringup-local-20260818
FROM ${ARTIFACT_BASE_IMAGE}

ARG DPU_IMAGE_SHA256
LABEL org.opencontainers.image.title="NICo local fake-DPU PXE artifacts"
LABEL org.opencontainers.image.description="NICo iPXE, a lab qcow imager masquerading as x86 scout, and the behavioral DPU OS"
LABEL io.vm.nico-local.dpu-image-sha256="${DPU_IMAGE_SHA256}"

COPY x86_64 /x86_64
