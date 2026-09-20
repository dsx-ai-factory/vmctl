#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}
snap=${VM_NICO_SNAP_COMMAND:-snap}
ip=${VM_NICO_IP_COMMAND:-ip}
environment_file=${VM_NICO_ENVIRONMENT_FILE:-/etc/vm/environment}
certificate_dir=${VM_NICO_CERTIFICATE_DIR:-/var/snap/microk8s/current/certs}
certificate_template=$certificate_dir/csr.conf.template
refresh_dir=${VM_NICO_CERTIFICATE_REFRESH_DIR:-/var/lib/vm/nico-cert-refresh}
last_refresh_dir=${VM_NICO_LAST_CERTIFICATE_REFRESH_DIR:-/var/lib/vm/nico-last-cert-refresh}

test -d "$refresh_dir" || exit 0

set -a
. "$environment_file"
set +a
dpf_api_vip=${NICO_DPF_K8S_API_VIP:-}
case "$dpf_api_vip" in
  *[!0-9A-Fa-f:.]*)
    echo "NICO_DPF_K8S_API_VIP is not an IP address: $dpf_api_vip" >&2
    exit 1
    ;;
esac

wait_for_microk8s_service_control() {
  timeout --foreground 900 "$snap" watch --last=service-control
  timeout --foreground 900 "$microk8s" status --wait-ready
}

retry_microk8s_service_change() (
  # The certificate watcher can start a new restart after our readiness wait,
  # including during refresh-certs itself. Retry only that service-control race.
  attempt=1
  while :; do
    if output=$("$@" 2>&1); then
      if [ -n "$output" ]; then
        printf '%s\n' "$output"
      fi
      return 0
    else
      result=$?
    fi
    printf '%s\n' "$output" >&2
    case "$output" in
      *'snap "microk8s" has "service-control" change in progress'*) ;;
      *) return "$result" ;;
    esac
    if [ "$attempt" -ge 3 ]; then
      return "$result"
    fi
    printf 'warning: MicroK8s service operation is busy (attempt %s/3); waiting before retry\n' \
      "$attempt" >&2
    wait_for_microk8s_service_control
    attempt=$((attempt + 1))
  done
)

wait_for_microk8s_service_control

placeholder_count=$(awk '$0 == "#MOREIPS" { count++ } END { print count + 0 }' \
  "$certificate_template")
portable_name_count=$(awk '$0 == "DNS.6 = nico-control-plane" { count++ } END { print count + 0 }' \
  "$certificate_template")
if [ -n "$dpf_api_vip" ]; then
  dpf_api_vip_count=$(awk -v address="$dpf_api_vip" \
    '$0 == "IP.3 = " address { count++ } END { print count + 0 }' \
    "$certificate_template")
  case "$placeholder_count:$portable_name_count:$dpf_api_vip_count" in
    1:0:0)
      sed -i \
        -e 's/^#MOREIPS$/DNS.6 = nico-control-plane/' \
        -e "/^DNS.6 = nico-control-plane$/a\\
IP.3 = $dpf_api_vip" \
        "$certificate_template"
      ;;
    0:1:1)
      ;;
    *)
      echo "MicroK8s certificate template has an unexpected portability identity" >&2
      echo "  dynamic IP placeholders: $placeholder_count" >&2
      echo "  stable DNS identities: $portable_name_count" >&2
      echo "  DPF API VIP identities: $dpf_api_vip_count" >&2
      exit 1
      ;;
  esac
else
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
fi

for certificate in server.crt front-proxy-client.crt; do
  retry_microk8s_service_change "$microk8s" refresh-certs --cert "$certificate"
  wait_for_microk8s_service_control
  current=$(openssl x509 -in "$certificate_dir/$certificate" -noout -fingerprint -sha256 |
    sed 's/^.*=//')
  previous=$(cat "$refresh_dir/$certificate.sha256")
  if [ "$current" = "$previous" ]; then
    echo "MicroK8s certificate was not refreshed: $certificate" >&2
    exit 1
  fi
done

retry_microk8s_service_change "$snap" restart microk8s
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
  if [ -n "$dpf_api_vip" ] && [ "$runtime_address" = "$dpf_api_vip" ]; then
    continue
  fi
  if openssl x509 -in "$certificate_dir/server.crt" -noout \
    -checkip "$runtime_address" >/dev/null 2>&1; then
    echo "MicroK8s serving certificate contains runtime address $runtime_address" >&2
    exit 1
  fi
done <"$current_addresses"
openssl x509 -in "$certificate_dir/server.crt" -noout \
  -checkhost nico-control-plane >/dev/null
if [ -n "$dpf_api_vip" ]; then
  openssl x509 -in "$certificate_dir/server.crt" -noout \
    -checkip "$dpf_api_vip" >/dev/null
fi

rm -rf "$last_refresh_dir"
mv "$refresh_dir" "$last_refresh_dir"
trap - EXIT HUP INT TERM
rm -f "$current_addresses"
