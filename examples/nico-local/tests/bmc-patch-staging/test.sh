#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
repo_root=$(cd -- "$(dirname -- "$0")/../../../.." && pwd)
lab=$repo_root/library/nico/lab
bmc=$repo_root/library/bmc/bmc-mock
fixture=$(mktemp -d /tmp/nico-bmc-patch-staging.XXXXXXXX)
trap 'rm -r -- "$fixture"' EXIT
mapfile -t patches < <(sed -n '/^for patch_file in /,/^done/p' "$bmc/build.sh" |
  sed -n 's/^  \([a-z-]*\.patch\).*/\1/p')
[[ ${#patches[@]} -gt 0 ]] || { echo 'Expected declared BMC patches' >&2; exit 1; }
[[ $(printf '%s\n' "${patches[@]}" | sort -u | wc -l) -eq ${#patches[@]} ]] || {
  echo 'BMC build declares duplicate patches' >&2; exit 1;
}
for patch in "${patches[@]}"; do
  destination=$(awk -v wanted="../../bmc/bmc-mock/$patch" '
    /^  provisioner "file" \{/ { source=""; destination="" }
    /^    source[[:space:]]*=/ { split($0, fields, "\""); source=fields[2] }
    /^    destination[[:space:]]*=/ { split($0, fields, "\""); destination=fields[2] }
    /^  }$/ { if (source == wanted) print destination; source=""; destination="" }
  ' "$lab/Image.pkr.hcl")
  [[ $destination == "/tmp/nico-bmc-mock-$patch" ]] || {
    echo "Lab image does not stage BMC build input: $patch" >&2; exit 1;
  }
  install -D -m 0644 "$bmc/$patch" "$fixture$destination"
done
# Execute the actual patch-install portion against a private staging root.
# Do not start Kubernetes, Docker, or a build from this packaging regression.
install() {
  [[ $1 != -d ]] || return 0
  [[ $# == 4 && $1 == -m ]] || { echo 'Unexpected install invocation' >&2; return 1; }
  case $3 in
    /tmp/nico-bmc-mock-*.patch)
      command install -D -m "$2" "$fixture$3" "$fixture$4" ;;
    *) return 0 ;;
  esac
}
source <(sed -n '/^install -d -m 0755 \/usr\/local\/libexec\/nico-bmc-mock$/,/^bmc_image=/{ /^bmc_image=/!p; }' "$lab/provision.sh")
for patch in "${patches[@]}"; do
  cmp "$bmc/$patch" "$fixture/usr/local/libexec/nico-bmc-mock/$patch"
done
echo 'All declared BMC patches reach the image builder unchanged'
