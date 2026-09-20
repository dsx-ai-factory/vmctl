#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
config=$example_dir/dpu/nico-local-dpf.tmpfiles.conf
grep -Fqx 'd /run/secrets/kubernetes.io/serviceaccount 0755 - - -' "$config"
grep -Fq 'source      = "nico-local-dpf.tmpfiles.conf"' "$example_dir/dpu/Image.pkr.hcl"
grep -Fq 'sudo install -m 0644 /tmp/nico-local-dpf.tmpfiles.conf /etc/tmpfiles.d/nico-local-dpf.conf' "$example_dir/dpu/Image.pkr.hcl"
fixture=$(mktemp -d)
trap 'rmdir "$fixture/run/secrets/kubernetes.io/serviceaccount" "$fixture/run/secrets/kubernetes.io" "$fixture/run/secrets" "$fixture/run" "$fixture"' EXIT
systemd-tmpfiles --create --root="$fixture" "$config"
test -d "$fixture/run/secrets/kubernetes.io/serviceaccount"
test "$(stat -c %a "$fixture/run/secrets/kubernetes.io/serviceaccount")" = 755
test -z "$(ls -A "$fixture/run/secrets/kubernetes.io/serviceaccount")"
systemd-tmpfiles --create --root="$fixture" "$config"
echo 'Native LLDP read-only /run supports the projected token mount without storing a host token.'
