#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/examples/nico-local-dpf" "$fixture/library/nico/lab"
cp "$example_dir/enroll.sh" "$example_dir/topology.sh" "$fixture/examples/nico-local-dpf/"
cat >"$fixture/examples/nico-local-dpf/get-token.sh" <<'EOF'
#!/bin/sh
printf 'fixture-token\n'
EOF
cat >"$fixture/library/nico/lab/configure-example.sh" <<'EOF'
#!/bin/sh
set -eu
test "$NICO_REST_URL" = "$EXPECTED_REST_URL"
test "$NICO_REST_TOKEN_FILE" = -
read -r token
test "$token" = fixture-token
EOF
cp "$fixture/library/nico/lab/configure-example.sh" "$fixture/library/nico/lab/wait-rest-api.sh"
chmod +x "$fixture/examples/nico-local-dpf/get-token.sh" "$fixture/library/nico/lab/"*.sh

for endpoint in '' http://127.0.0.1:28388/v2/org/ncx/nico; do
  export NICO_LOCAL_REST_API=$endpoint
  export EXPECTED_REST_URL=${endpoint:-http://127.0.0.1:18388/v2/org/ncx/nico}
  VM_BIN=/bin/true bash "$fixture/examples/nico-local-dpf/enroll.sh"
  # Exercise the same readiness invocation used after preparation, with its
  # existing guest/image creation steps excluded from this focused test.
  source_block=$(sed -n '/^# The control-plane first-boot/,/^# The control-plane finalizer/p' "$example_dir/prepare.sh")
  VM_BIN=/bin/true bash -euc '
    repo_root=$1
    example_dir=$repo_root/examples/nico-local-dpf
    eval "$2"
  ' rest-url-test "$fixture" "$source_block"
done
printf 'Preparation and enrollment honor the selected REST endpoint.\n'
