# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Minimal upstream packaging contract fixture; not used to build a real image.
FROM nvcr.io/nvidia/distroless/cc:v3.2.1-dev
COPY --chmod=755 target/aarch64-unknown-linux-gnu/release/carbide-fmds /usr/bin/carbide-fmds
ENTRYPOINT ["/usr/bin/carbide-fmds"]
