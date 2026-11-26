# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
FROM ubuntu:26.04@sha256:065aa8626841f16057b78b027b464cd59c4fac36c204c72dcbf48d66f5fa8a96
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends build-essential chrpath cpio diffstat file gawk git iproute2 iputils-ping libacl1 locales lz4 python3 python3-pexpect python3-pip rpcsvc-proto socat unzip wget xz-utils zstd ca-certificates bzip2 && locale-gen en_US.UTF-8
ENV LANG=en_US.UTF-8
USER ubuntu
