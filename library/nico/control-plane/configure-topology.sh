#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

environment_file=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
prepare_values=${VM_NICO_PREPARE_CORE_VALUES_COMMAND:-/usr/local/libexec/vm-nico-prepare-core-values}
metallb_template=${VM_NICO_METALLB_TEMPLATE:-/usr/share/nico/metallb-config.yaml}
microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}
source_dir=${VM_NICO_SOURCE_DIR:-/opt/nico}
runtime_dir=${VM_NICO_TOPOLOGY_RUNTIME_DIR:-/run/vm-nico-topology}
image_registry_file=${VM_NICO_IMAGE_REGISTRY_FILE:-/usr/share/nico/image-registry}
image_tag_file=${VM_NICO_IMAGE_TAG_FILE:-/usr/share/nico/image-tag}

set -a
. "$environment_file"
set +a

case "${NICO_CONFIGURE_TOPOLOGY:-false}" in
  true) ;;
  false) exit 0 ;;
  *) echo "NICO_CONFIGURE_TOPOLOGY must be true or false" >&2; exit 1 ;;
esac

: "${NICO_SITE_METALLB_INTERNAL_RANGE:?NICO_SITE_METALLB_INTERNAL_RANGE is required}"
: "${NICO_SITE_METALLB_EXTERNAL_RANGE:?NICO_SITE_METALLB_EXTERNAL_RANGE is required}"

image_registry=$(cat "$image_registry_file")
image_tag=$(cat "$image_tag_file")
values=$runtime_dir/nico-core-values.yaml
metallb=$runtime_dir/metallb-config.yaml

install -d -m 0700 "$runtime_dir"
python3 "$prepare_values" \
  "$source_dir/helm-prereqs/values/nico-core.yaml" \
  "$values" \
  "$image_registry" \
  "$image_tag"
sed \
  -e "s|NICO_SITE_METALLB_INTERNAL_RANGE|$NICO_SITE_METALLB_INTERNAL_RANGE|g" \
  -e "s|NICO_SITE_METALLB_EXTERNAL_RANGE|$NICO_SITE_METALLB_EXTERNAL_RANGE|g" \
  "$metallb_template" >"$metallb"

"$microk8s" status --wait-ready >/dev/null
"$microk8s" kubectl apply -f "$metallb" >/dev/null
(
  cd "$source_dir"
  "$microk8s" helm3 upgrade nico ./helm \
    --namespace nico-system \
    -f "$values" \
    --set-string "global.image.repository=$image_registry/nvmetal-carbide" \
    --set-string "global.image.tag=$image_tag" \
    --timeout 600s
)
# A site-config-only Helm change does not alter the pod template. Restart the
# API so it reads the cloud-init topology before discovery begins.
"$microk8s" kubectl rollout restart deployment/nico-api \
  -n nico-system >/dev/null
