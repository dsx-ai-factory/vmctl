# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

ARG ARTIFACT_BASE_IMAGE=localhost:5000/nico/nvmetal-carbide:dns-bringup-local-20260818
FROM ${ARTIFACT_BASE_IMAGE}

ARG DPU_IMAGE_SHA256
ARG DPU_IMAGE_HASH
LABEL org.opencontainers.image.title="NICo local fake-DPU PXE artifacts"
LABEL org.opencontainers.image.description="An ARM lab qcow imager and the behavioral DPU OS"
LABEL io.vm.nico-local.dpu-image-sha256="${DPU_IMAGE_SHA256}"
LABEL io.vm.nico-local.dpu-image-hash="${DPU_IMAGE_HASH}"

COPY nico-local-tftpd /usr/local/bin/nico-local-tftpd
COPY aarch64 /aarch64
COPY dpu-image /dpu-image
