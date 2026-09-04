#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}
snap=${VM_NICO_SNAP_COMMAND:-snap}
ip=${VM_NICO_IP_COMMAND:-ip}
certificate_dir=${VM_NICO_CERTIFICATE_DIR:-/var/snap/microk8s/current/certs}
certificate_template=$certificate_dir/csr.conf.template
refresh_dir=${VM_NICO_CERTIFICATE_REFRESH_DIR:-/var/lib/vm/nico-cert-refresh}
last_refresh_dir=${VM_NICO_LAST_CERTIFICATE_REFRESH_DIR:-/var/lib/vm/nico-last-cert-refresh}

test -d "$refresh_dir" || exit 0

wait_for_microk8s_service_control() {
  timeout --foreground 900 "$snap" watch --last=service-control
  timeout --foreground 900 "$microk8s" status --wait-ready
}

wait_for_microk8s_service_control

placeholder_count=$(awk '$0 == "#MOREIPS" { count++ } END { print count + 0 }' \
  "$certificate_template")
portable_name_count=$(awk '$0 == "DNS.6 = nico-control-plane" { count++ } END { print count + 0 }' \
  "$certificate_template")
case "$placeholder_count:$portable_name_count" in
  1:0)
    sed -i 's/^#MOREIPS$/DNS.6 = nico-control-plane/' "$certificate_template"
    ;;
  0:1)
    ;;
  *)
    echo "MicroK8s certificate template has an unexpected portability identity" >&2
    echo "  dynamic IP placeholders: $placeholder_count" >&2
    echo "  stable DNS identities: $portable_name_count" >&2
    exit 1
    ;;
esac

for certificate in server.crt front-proxy-client.crt; do
  "$microk8s" refresh-certs --cert "$certificate"
  wait_for_microk8s_service_control
  current=$(openssl x509 -in "$certificate_dir/$certificate" -noout -fingerprint -sha256 |
    sed 's/^.*=//')
  previous=$(cat "$refresh_dir/$certificate.sha256")
  if [ "$current" = "$previous" ]; then
    echo "MicroK8s certificate was not refreshed: $certificate" >&2
    exit 1
  fi
done

"$snap" restart microk8s
wait_for_microk8s_service_control

current_addresses=$(mktemp)
trap 'rm -f "$current_addresses"' EXIT HUP INT TERM
"$ip" -o address show scope global |
  awk '{address=$4; sub(/\/.*/, "", address); print address}' |
  LC_ALL=C sort -u >"$current_addresses"
while IFS= read -r build_address; do
  test -n "$build_address" || continue
  if openssl x509 -in "$certificate_dir/server.crt" -noout \
    -checkip "$build_address" >/dev/null 2>&1; then
    echo "MicroK8s serving certificate retained build address $build_address" >&2
    exit 1
  fi
done <"$refresh_dir/build-addresses"

while IFS= read -r runtime_address; do
  test -n "$runtime_address" || continue
  if openssl x509 -in "$certificate_dir/server.crt" -noout \
    -checkip "$runtime_address" >/dev/null 2>&1; then
    echo "MicroK8s serving certificate contains runtime address $runtime_address" >&2
    exit 1
  fi
done <"$current_addresses"
openssl x509 -in "$certificate_dir/server.crt" -noout \
  -checkhost nico-control-plane >/dev/null

rm -rf "$last_refresh_dir"
mv "$refresh_dir" "$last_refresh_dir"
trap - EXIT HUP INT TERM
rm -f "$current_addresses"
