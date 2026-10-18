#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

machine_id=
server_uri=
pxe_uri=
cli_cmd=auto-detect
for parameter in $(cat /proc/cmdline); do
  case "$parameter" in
    machine_id=*) machine_id=${parameter#machine_id=} ;;
    server_uri=*) server_uri=${parameter#server_uri=} ;;
    pxe_uri=*) pxe_uri=${parameter#pxe_uri=} ;;
    cli_cmd=*) cli_cmd=${parameter#cli_cmd=} ;;
  esac
done

for required in machine_id server_uri pxe_uri; do
  eval "value=\${$required}"
  if [ -z "$value" ]; then
    echo "NICo local Scout is missing kernel parameter: $required" >&2
    exit 1
  fi
done

{
  cat /opt/forge/forge-scout.env.template
  printf 'server_uri=%s\n' "$server_uri"
  printf 'machine_id=%s\n' "$machine_id"
  printf 'cli_cmd=%s\n' "$cli_cmd"
} >/opt/forge/forge-scout.env

curl --fail --show-error --silent \
  --retry 5 --retry-all-errors \
  --output /opt/forge/forge_root.pem \
  "${pxe_uri%/}/api/v0/tls/root_ca"

install -d -m 0700 /root/.ssh
if [ ! -f /root/.ssh/privatekey.pem ]; then
  ssh-keygen -t rsa -b 4096 -f /root/.ssh/privatekey.pem -q -N ''
  ssh-keyscan -p 22 127.0.0.1 >/root/.ssh/known_hosts
  cat /root/.ssh/privatekey.pem.pub >>/root/.ssh/authorized_keys
fi

/opt/forge/forge-scout-network.sh ||
  echo 'Scout NIC filtering failed; continuing startup' >&2
