#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")" && pwd)
"$example/scripts/check-host.sh"
[[ $# == 2 ]] || { echo 'Usage: provision-infrastructure.sh PROVISIONING_ARTIFACTS TEST_IMAGES' >&2; exit 2; }
artifacts=$(cd -- "$1" && pwd)
images=$(cd -- "$2" && pwd)
(cd "$artifacts" && sha256sum --check SHA256SUMS)
(cd "$images" && sha256sum --check SHA256SUMS)
references=$(mktemp)
trap 'rm -f -- "$references"' EXIT
cat "$images/references" >"$references"
vm shell dpf-infrastructure -- sudo install -d -o vm -g vm /var/tmp/dpf-provisioning
for file in bmc-proxy dpu.bfb dpu-installer-template.img; do
  vm cp "$artifacts/$file" "dpf-infrastructure:/var/tmp/dpf-provisioning/$file"
done
vm cp "$images/images.tar" dpf-infrastructure:/var/tmp/dpf-provisioning/test-images.tar
if [[ -n ${BMC_MOCK_ARCHIVE:-} ]]; then
  : "${BMC_MOCK_IMAGE:?Set the image reference contained in BMC_MOCK_ARCHIVE}"
  vm cp "$BMC_MOCK_ARCHIVE" dpf-infrastructure:/var/tmp/dpf-provisioning/bmc.tar
  printf '%s\n' "$BMC_MOCK_IMAGE" >>"$references"
fi
vm cp "$references" dpf-infrastructure:/var/tmp/dpf-provisioning/image-references
vm cp "$example/scripts/install-provisioning-services.sh" dpf-infrastructure:/tmp/dpf-install-provisioning-services.sh
vm shell dpf-infrastructure -- sudo bash /tmp/dpf-install-provisioning-services.sh /var/tmp/dpf-provisioning
vm shell dpf-infrastructure -- sudo rm -rf /var/tmp/dpf-provisioning
