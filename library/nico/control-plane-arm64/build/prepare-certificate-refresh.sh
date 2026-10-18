#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

certificate_dir=/var/snap/microk8s/current/certs
refresh_dir=/var/lib/vm/nico-cert-refresh
install -d -m 0755 /var/lib/vm
temporary=$(mktemp -d /var/lib/vm/.nico-cert-refresh.XXXXXX)
trap 'rm -rf "$temporary"' EXIT HUP INT TERM

for certificate in server.crt front-proxy-client.crt; do
  test -s "$certificate_dir/$certificate"
  openssl x509 -in "$certificate_dir/$certificate" -noout -fingerprint -sha256 |
    sed 's/^.*=//' >"$temporary/$certificate.sha256"
done
ip -o address show scope global |
  awk '{address=$4; sub(/\/.*/, "", address); print address}' |
  LC_ALL=C sort -u >"$temporary/build-addresses"

rm -rf "$refresh_dir"
mv "$temporary" "$refresh_dir"
chmod -R u=rwX,go=rX "$refresh_dir"
trap - EXIT HUP INT TERM
