#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -eq 1 ] || {
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
}
source_dir=$(CDPATH= cd -- "$1" && pwd)
registry=${NICO_DPF_BUILD_REGISTRY:-localhost:32000/nico}
image_tag=${NICO_DPF_BUILD_IMAGE_TAG:-nico-local}
chart_version=${NICO_DPF_BUILD_CHART_VERSION:-0.1.0}

case "$registry" in
  *[!A-Za-z0-9./:-]*|'') echo "invalid DPF build registry: $registry" >&2; exit 2 ;;
esac
case "$image_tag" in
  *[!A-Za-z0-9_.-]*|'') echo "invalid DPF image tag: $image_tag" >&2; exit 2 ;;
esac
case "$chart_version" in
  *[!A-Za-z0-9_.+-]*|'') echo "invalid DPF chart version: $chart_version" >&2; exit 2 ;;
esac

binary=$source_dir/target-arm64-local/aarch64-unknown-linux-gnu/release/carbide-fmds
[ -x "$binary" ] || {
  echo "arm64 FMDS binary is missing: $binary" >&2
  exit 1
}

build_dir=$(mktemp -d /tmp/nico-local-dpf-payloads.XXXXXX)
cleanup() {
  status=$?
  trap - EXIT
  if ! rm -r -- "$build_dir"; then
    echo "failed to remove temporary DPF build files: $build_dir" >&2
    status=1
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

# Keep NICo's runtime image unchanged. Stage our cross-built binary at the
# path its Dockerfile expects, without modifying the source tree or recipe.
fmds_context=$build_dir/fmds
install -D -m 0755 "$binary" \
  "$fmds_context/target/aarch64-unknown-linux-gnu/release/carbide-fmds"
docker buildx build --platform linux/arm64 --push \
  --file "$source_dir/bluefield/containers/carbide-fmds/Dockerfile" \
  --tag "$registry/carbide-fmds:$image_tag" "$fmds_context"
docker buildx build --platform linux/arm64 --push \
  --file "$source_dir/bluefield/containers/otelcol-contrib/Dockerfile" \
  --tag "$registry/otelcol-contrib:$image_tag" "$source_dir"
docker buildx build --platform linux/arm64 --push \
  --file "$source_dir/bluefield/containers/transceiver-exporter/Dockerfile" \
  --tag "$registry/transceiver-exporter:$image_tag" "$source_dir"

chart_dir=$build_dir/charts
install -d -m 0755 "$chart_dir/source"
cp -a "$source_dir/bluefield/charts/." "$chart_dir/source/"
for chart in nico-dpu-agent nico-dhcp-server nico-fmds nico-otelcol; do
  helm package "$chart_dir/source/$chart" \
    --destination "$chart_dir" \
    --version "$chart_version" \
    --app-version "$image_tag" >/dev/null
  helm push --plain-http "$chart_dir/$chart-$chart_version.tgz" "oci://$registry" >/dev/null
done
