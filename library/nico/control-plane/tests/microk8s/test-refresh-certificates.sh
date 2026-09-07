#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

test_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
nico_dir=$(CDPATH= cd -- "$test_dir/../.." && pwd)
work_dir=$(mktemp -d)
trap 'rm -rf -- "$work_dir"' EXIT HUP INT TERM

certificate_dir=$work_dir/certs
refresh_dir=$work_dir/refresh
last_refresh_dir=$work_dir/last-refresh
new_certificate_dir=$work_dir/new-certs
command_dir=$work_dir/commands
command_log=$work_dir/commands.log
service_state=$work_dir/service-state
environment_file=$work_dir/environment
install -d -m 0755 \
  "$certificate_dir" \
  "$refresh_dir" \
  "$new_certificate_dir" \
  "$command_dir" \
  "$service_state"

printf '%s\n' '#MOREIPS' >"$certificate_dir/csr.conf.template"
: >"$refresh_dir/build-addresses"
printf '%s\n' 'NICO_DPF_K8S_API_VIP=192.168.50.250' >"$environment_file"

for certificate in server.crt front-proxy-client.crt; do
  common_name=${certificate%.crt}-old
  openssl req -x509 -newkey rsa:2048 -nodes -days 1 \
    -subj "/CN=$common_name" \
    -keyout "$work_dir/${certificate%.crt}-old.key" \
    -out "$certificate_dir/$certificate" >/dev/null 2>&1
  openssl x509 -in "$certificate_dir/$certificate" -noout \
    -fingerprint -sha256 | sed 's/^.*=//' \
      >"$refresh_dir/$certificate.sha256"
done

openssl req -x509 -newkey rsa:2048 -nodes -days 1 \
  -subj '/CN=nico-control-plane' \
  -addext 'subjectAltName=DNS:nico-control-plane,IP:192.168.50.250' \
  -keyout "$work_dir/server-new.key" \
  -out "$new_certificate_dir/server.crt" >/dev/null 2>&1
openssl req -x509 -newkey rsa:2048 -nodes -days 1 \
  -subj '/CN=front-proxy-client-new' \
  -keyout "$work_dir/front-proxy-client-new.key" \
  -out "$new_certificate_dir/front-proxy-client.crt" >/dev/null 2>&1

: >"$service_state/pending"
cat >"$command_dir/microk8s" <<'SCRIPT'
#!/bin/sh
set -eu
printf 'microk8s %s\n' "$*" >>"$VM_NICO_REFRESH_TEST_LOG"
case "$*" in
  'status --wait-ready')
    test -f "$VM_NICO_REFRESH_TEST_STATE/settled"
    ;;
  'refresh-certs --cert server.crt')
    test -f "$VM_NICO_REFRESH_TEST_STATE/settled" || {
      echo 'simulated overlapping service-control change' >&2
      exit 1
    }
    rm -f "$VM_NICO_REFRESH_TEST_STATE/settled"
    : >"$VM_NICO_REFRESH_TEST_STATE/pending"
    cp "$VM_NICO_REFRESH_TEST_NEW_CERTS/server.crt" \
      "$VM_NICO_CERTIFICATE_DIR/server.crt"
    ;;
  'refresh-certs --cert front-proxy-client.crt')
    test -f "$VM_NICO_REFRESH_TEST_STATE/settled" || {
      echo 'simulated overlapping service-control change' >&2
      exit 1
    }
    rm -f "$VM_NICO_REFRESH_TEST_STATE/settled"
    : >"$VM_NICO_REFRESH_TEST_STATE/pending"
    cp "$VM_NICO_REFRESH_TEST_NEW_CERTS/front-proxy-client.crt" \
      "$VM_NICO_CERTIFICATE_DIR/front-proxy-client.crt"
    ;;
  *) exit 2 ;;
esac
SCRIPT

cat >"$command_dir/snap" <<'SCRIPT'
#!/bin/sh
set -eu
printf 'snap %s\n' "$*" >>"$VM_NICO_REFRESH_TEST_LOG"
case "$*" in
  'watch --last=service-control')
    if test -f "$VM_NICO_REFRESH_TEST_STATE/pending"; then
      rm -f "$VM_NICO_REFRESH_TEST_STATE/pending"
      : >"$VM_NICO_REFRESH_TEST_STATE/settled"
    fi
    ;;
  'restart microk8s')
    test -f "$VM_NICO_REFRESH_TEST_STATE/settled"
    rm -f "$VM_NICO_REFRESH_TEST_STATE/settled"
    : >"$VM_NICO_REFRESH_TEST_STATE/pending"
    ;;
  *) exit 2 ;;
esac
SCRIPT
chmod +x "$command_dir/microk8s" "$command_dir/snap"

VM_NICO_MICROK8S_COMMAND="$command_dir/microk8s" \
VM_NICO_SNAP_COMMAND="$command_dir/snap" \
VM_NICO_IP_COMMAND=true \
VM_NICO_ENVIRONMENT_FILE="$environment_file" \
VM_NICO_CERTIFICATE_DIR="$certificate_dir" \
VM_NICO_CERTIFICATE_REFRESH_DIR="$refresh_dir" \
VM_NICO_LAST_CERTIFICATE_REFRESH_DIR="$last_refresh_dir" \
VM_NICO_REFRESH_TEST_LOG="$command_log" \
VM_NICO_REFRESH_TEST_STATE="$service_state" \
VM_NICO_REFRESH_TEST_NEW_CERTS="$new_certificate_dir" \
  sh "$nico_dir/refresh-certificates.sh"

cat >"$work_dir/commands.expected" <<'EOF'
snap watch --last=service-control
microk8s status --wait-ready
microk8s refresh-certs --cert server.crt
snap watch --last=service-control
microk8s status --wait-ready
microk8s refresh-certs --cert front-proxy-client.crt
snap watch --last=service-control
microk8s status --wait-ready
snap restart microk8s
snap watch --last=service-control
microk8s status --wait-ready
EOF
cmp "$work_dir/commands.expected" "$command_log"
test ! -e "$refresh_dir"
test -d "$last_refresh_dir"
grep -Fxq 'DNS.6 = nico-control-plane' "$certificate_dir/csr.conf.template"
grep -Fxq 'IP.3 = 192.168.50.250' "$certificate_dir/csr.conf.template"
openssl x509 -in "$certificate_dir/server.crt" -noout \
  -checkip 192.168.50.250 >/dev/null
