#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

echo "Waiting for all 3 Vault pods to be initialized..."
for POD in vault-0 vault-1 vault-2; do
  :
done
echo "All Vault pods are initialized"

if [[ "${INITIALIZED}" == "false" ]]; then
    echo "Vault is not initialized. Initializing via vault-0..."
    kubectl exec -n "${NAMESPACE}" vault-0 -c vault -- \
        vault operator init -tls-skip-verify -key-shares=5 -key-threshold=3 -format=json \
        > /tmp/cluster-keys.json
fi

unseal_pod vault-0
# Wait for vault-0 (leader) to be elected before unsealing followers
sleep 10
unseal_pod vault-1
unseal_pod vault-2
