#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
# Run in the BitBake builder with the build directory mounted at /work.
set -eo pipefail
revision=da6ef3c762ca94a5b36e39e2f8295822752eac6e
cd "/work/openbmc-$revision"
export TEMPLATECONF="$PWD/meta-phosphor/conf/templates/default"
source oe-init-build-env /work/build
sed -i 's/^MACHINE_FEATURES_BACKFILL_CONSIDERED/MACHINE_FEATURES_OPTED_OUT/' conf/local.conf
if ! grep -q /work/meta-vmctl conf/bblayers.conf; then
    echo 'BBLAYERS += "/work/meta-vmctl"' >> conf/bblayers.conf
fi
if ! grep -q '^MACHINE = "qemuarm64"' conf/local.conf; then
    cat >> conf/local.conf <<'CONFIG'
MACHINE = "qemuarm64"
MACHINE_FEATURES:append = " efi"
BB_NUMBER_THREADS = "6"
PARALLEL_MAKE = "-j6"
CONFIG
fi
exec bitbake vmctl-openbmc
