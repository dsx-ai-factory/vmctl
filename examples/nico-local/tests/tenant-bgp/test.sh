#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
image_recipe=$example_dir/host-os/build/Image.pkr.hcl
service=$example_dir/host-os/build/nico-local-tenant-bgp.service

(cd "$repo_root" && go test ./examples/nico-local/src/tenant-bgp)
grep -Fq 'source      = "inputs/nico_local_tenant_bgp_binary"' "$image_recipe"
grep -Fq 'source      = "inputs/nico_local_tenant_bgp_binary"' "$image_recipe"
grep -Fq 'apt-get install -y --no-install-recommends curl frr netcat-openbsd' "$image_recipe"
grep -Fq "sed -i 's/^bgpd=no/bgpd=yes/' /etc/frr/daemons" "$image_recipe"
grep -Fq 'systemctl enable frr.service nico-local-tenant-bgp.service' "$image_recipe"
grep -Fq 'ExecStart=/usr/local/libexec/nico-local-tenant-bgp' "$service"
grep -Fq 'ExecStartPost=/usr/bin/systemctl restart frr.service' "$service"
if grep -Fq 'try-reload-or-restart frr.service' "$service"; then
  echo 'tenant BGP setup relies on the omitted frr-pythontools reload helper' >&2
  exit 1
fi
grep -Fq 'Restart=on-failure' "$service"
grep -Fq 'systemctl is-active --quiet nico-local-tenant-bgp.service' \
  "$example_dir/verify-tenant.sh"

echo 'NICo-local FNN hosts run a real tenant BGP speaker configured from FMDS.'
