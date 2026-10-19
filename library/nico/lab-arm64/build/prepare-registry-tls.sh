#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
state_dir=/var/lib/nico-local/dpf-registry
install -d -m 0700 "$state_dir"
create_certificate() {
  name=$1
  address=$2
  certificate=$state_dir/$name.crt
  key=$state_dir/$name.key
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 \
    -subj "/CN=$name" -addext "subjectAltName=IP:$address" \
    -keyout "$key" -out "$certificate" >/dev/null 2>&1
  chmod 0600 "$key"
  chmod 0644 "$certificate"
}

create_certificate registry 192.168.49.250
