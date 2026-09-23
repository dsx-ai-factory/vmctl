#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Execute the unit's actual command with a stub; never configure host networking.
set -euo pipefail
directory=$(cd -- "$(dirname -- "$0")" && pwd)
example=$(cd -- "$directory/../.." && pwd)
scratch=$(mktemp -d /tmp/nico-vf-startup.XXXXXXXX)
trap 'rm -r -- "$scratch"' EXIT
export VF_STARTUP_TEST_DIR="$scratch" SIDE=dpu WIRE=host0 PF=0 VF=3
cp "$directory/testdata/startup-command.sh" "$scratch/vf-link"
chmod +x "$scratch/vf-link"
command=$(sed -n 's/^ExecStart=//p' "$example/dpu/nico-local-vf-link@.service")
command=${command//\/usr\/local\/libexec\/nico-local-vf-link/$scratch/vf-link}
command=${command//\/run\/lock\//$scratch/}
[[ -n $command ]]
bash -c "$command" > "$scratch/first.log" 2>&1 &
first=$!
for attempt in {1..100}; do
  [[ -d $scratch/critical ]] && break
  sleep 0.01
done
if [[ ! -d $scratch/critical ]]; then
  wait "$first"
  echo 'First VF command never entered hardware initialization' >&2
  exit 1
fi
PF=1 bash -c "$command" > "$scratch/second.log" 2>&1 &
second=$!
sleep 0.1
touch "$scratch/release"
status=0
wait "$first" || status=$?
wait "$second" || status=$?
cat "$scratch/first.log" "$scratch/second.log"
[[ $status == 0 ]]
[[ $(wc -l < "$scratch/completed") == 2 ]]
echo 'PASS: simultaneous VF units serialize shared-wire initialization'
