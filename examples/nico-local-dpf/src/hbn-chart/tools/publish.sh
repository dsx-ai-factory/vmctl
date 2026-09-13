#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Explicit publication only. Does not log in, change Kubernetes or invoke Git.
set -euo pipefail
[[ $# -ge 1 && $# -le 2 && $1 == oci://* && ${2:-} =~ ^(--plain-http)?$ ]] || {
  echo 'Usage: publish.sh OCI_REPOSITORY [--plain-http]' >&2; exit 2;
}
chart=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
# The hardware-consumer chart uses the same publisher, not a second build path.
chart=${CHART_DIRECTORY:-$chart}
helm=${HELM:-helm}
work=$(mktemp -d "${TMPDIR:-/tmp}/nico-hbn-chart.XXXXXXXX")
cleanup() {
  local status=$?
  trap - EXIT
  if ! rm -r -- "$work"; then echo "Could not remove chart workspace: $work" >&2; status=1; fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
"$helm" lint "$chart" --strict
"$helm" package "$chart" --destination "$work"
packages=("$work"/*.tgz)
[[ ${#packages[@]} == 1 && -f ${packages[0]} ]]
"$helm" push "${packages[0]}" "$1" ${2:+"$2"}
