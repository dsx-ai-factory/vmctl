#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

test_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
nico_dir=$(CDPATH= cd -- "$test_dir/../.." && pwd)
fixture_dir=$(mktemp -d)
trap 'rm -rf -- "$fixture_dir"' EXIT HUP INT TERM

cat >"$fixture_dir/deployment.yaml" <<'EOF'
apiVersion: apps/v1
kind: Deployment
spec:
  replicas: 1
  strategy:
    type: RollingUpdate
  template: {}
EOF

python3 "$nico_dir/prepare-api-chart.py" "$fixture_dir/deployment.yaml"

cat >"$fixture_dir/expected.yaml" <<'EOF'
apiVersion: apps/v1
kind: Deployment
spec:
  replicas: 1
  strategy:
    # The NICo-local control plane cannot reserve a second 8 GiB API pod.
    type: Recreate
  template: {}
EOF
cmp "$fixture_dir/expected.yaml" "$fixture_dir/deployment.yaml"

cat >"$fixture_dir/unexpected.yaml" <<'EOF'
apiVersion: apps/v1
kind: Deployment
spec:
  strategy:
    type: Recreate
EOF
if python3 "$nico_dir/prepare-api-chart.py" "$fixture_dir/unexpected.yaml" \
    >"$fixture_dir/unexpected.stdout" 2>"$fixture_dir/unexpected.stderr"; then
  echo "NICo API chart preparation unexpectedly accepted an unknown strategy" >&2
  exit 1
fi
grep -Fq \
  'upstream NICo API deployment contains 0 RollingUpdate strategy blocks; expected exactly one' \
  "$fixture_dir/unexpected.stderr"
