#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)

case "$(uname -m)" in
  x86_64) stack_file=vm-amd64.yaml ;;
  aarch64|arm64) stack_file=vm-arm64.yaml ;;
  *)
    printf 'Unsupported host architecture: %s\n' "$(uname -m)" >&2
    exit 1
    ;;
esac

vm stack up --build -f "$example_dir/$stack_file"
vm cp "$example_dir/hello.yaml" microk8s:/tmp/hello.yaml
vm shell microk8s -- sudo microk8s kubectl apply -f /tmp/hello.yaml
vm shell microk8s -- sudo microk8s kubectl rollout status deployment/hello --timeout=180s
curl --fail --silent --show-error http://127.0.0.1:8889 >/dev/null
printf '%s\n' 'MicroK8s is serving nginx on http://127.0.0.1:8889'
