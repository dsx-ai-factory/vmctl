#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

example_dir=$(cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(cd -- "$example_dir/../.." && pwd)
KUBECTL_BIN=${KUBECTL_BIN:-$example_dir/guest-kubectl.sh}
KUBECONFIG=${KUBECONFIG:-/dev/null}
registry=${NICO_LOCAL_REGISTRY_ENDPOINT:?NICO_LOCAL_REGISTRY_ENDPOINT is required}
tag=${NICO_LOCAL_NICO_TAG:-nico-local}
api_hostname=${NICO_LOCAL_CORE_HOSTNAME:-nico-api.nico-system.svc.cluster.local}
namespace=nico-system
# DPF lab mocks reset their account state on restart. Seed per-DPU factory
# credentials before discovery so NICo does not rotate these disposable BMCs.
dpu_count=${NICO_LOCAL_MOCK_DPU_COUNT:-0}
case "$dpu_count" in
  0|[2-8]) ;;
  *) echo 'NICO_LOCAL_MOCK_DPU_COUNT must be 0 or an integer from 2 through 8' >&2; exit 2 ;;
esac

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/nico-local-credentials.XXXXXX")
case "$work_dir" in
  "${TMPDIR:-/tmp}"/nico-local-credentials.*) ;;
  *) printf 'refusing unsafe credential workspace: %s\n' "$work_dir" >&2; exit 1 ;;
esac
cleanup() {
  status=$?
  trap - EXIT
  cleanup_status=0
  if ! cleanup_error=$("$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" delete \
      job/nico-local-seed-credentials \
      secret/nico-local-admin-client \
      secret/nico-local-credential-values \
      -n "$namespace" --ignore-not-found 2>&1); then
    echo "warning: could not remove temporary NICo credential resources" >&2
    printf '  namespace: %s\n' "$namespace" >&2
    printf '  system error: %s\n' "$cleanup_error" >&2
    cleanup_status=1
  fi
  if ! cleanup_error=$(rm -rf -- "$work_dir" 2>&1); then
    echo "warning: could not remove the temporary NICo credential workspace" >&2
    printf '  expected path: %s\n' "$work_dir" >&2
    printf '  system error: %s\n' "$cleanup_error" >&2
    cleanup_status=1
  fi
  if [ "$status" -eq 0 ] && [ "$cleanup_status" -ne 0 ]; then
    status=$cleanup_status
  fi
  exit "$status"
}
trap cleanup EXIT

vault_token=$("$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" -n vault \
  get secret vaultroottoken -o jsonpath='{.data.token}' | base64 -d)
printf '%s\n' "$vault_token" |
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" -n vault exec -i vault-0 -- \
    sh -c 'read -r VAULT_TOKEN; export VAULT_TOKEN VAULT_SKIP_VERIFY=true
      vault write -format=json nicoca/issue/nico-cluster common_name="$1" ttl=1h' \
    _ "$api_hostname" >"$work_dir/certificate.json"
unset vault_token

jq -er '.data.certificate' "$work_dir/certificate.json" >"$work_dir/client.crt"
jq -er '.data.private_key' "$work_dir/certificate.json" >"$work_dir/client.key"
jq -er '.data.issuing_ca' "$work_dir/certificate.json" >"$work_dir/ca.crt"
chmod 0600 "$work_dir/client.key"

printf '%s' 'nico-local-rotated' >"$work_dir/bmc-root"
printf '%s' 'nico-local-uefi' >"$work_dir/host-uefi"
printf '%s' 'nico-local-uefi' >"$work_dir/dpu-uefi"
printf '%s' 'factory_password' >"$work_dir/host-factory"
printf '%s' '0penBmc' >"$work_dir/dpu-factory"
chmod 0600 "$work_dir"/bmc-root "$work_dir"/*-uefi "$work_dir"/*-factory

"$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" create secret generic \
  nico-local-admin-client -n "$namespace" \
  --from-file=client.crt="$work_dir/client.crt" \
  --from-file=client.key="$work_dir/client.key" \
  --from-file=ca.crt="$work_dir/ca.crt" \
  --dry-run=client -o yaml |
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" apply -f - >/dev/null
"$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" create secret generic \
  nico-local-credential-values -n "$namespace" \
  --from-file=bmc-root="$work_dir/bmc-root" \
  --from-file=host-uefi="$work_dir/host-uefi" \
  --from-file=dpu-uefi="$work_dir/dpu-uefi" \
  --from-file=host-factory="$work_dir/host-factory" \
  --from-file=dpu-factory="$work_dir/dpu-factory" \
  --dry-run=client -o yaml |
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" apply -f - >/dev/null

lb_ip=$("$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" get service nico-api-external \
  -n "$namespace" -o jsonpath='{.status.loadBalancer.ingress[0].ip}')
[[ -n "$lb_ip" ]] || {
  printf 'nico-api-external has no load-balancer address\n' >&2
  exit 1
}

"$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" delete job nico-local-seed-credentials \
  -n "$namespace" --ignore-not-found >/dev/null
cat <<EOF | "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" apply -f - >/dev/null
apiVersion: batch/v1
kind: Job
metadata:
  name: nico-local-seed-credentials
  namespace: $namespace
spec:
  backoffLimit: 0
  activeDeadlineSeconds: 180
  template:
    spec:
      restartPolicy: Never
      hostAliases:
        - ip: "$lb_ip"
          hostnames: ["$api_hostname"]
      volumes:
        - name: client
          secret:
            secretName: nico-local-admin-client
      containers:
        - name: admin-cli
          image: "$registry/nico/nvmetal-carbide:$tag"
          command: ["/bin/sh", "-ceu"]
          args:
            - |
              cli=/opt/carbide/nico-admin-cli
              add_once() {
                if output=\$("\$cli" "\$@" 2>&1); then
                  return 0
                fi
                case "\$output" in
                  *"already exists"*) return 0 ;;
                  *) printf '%s\n' "\$output" >&2; return 1 ;;
                esac
              }
              add_once credential add-bmc --kind=site-wide-root --username=root --password="\$BMC_ROOT"
              add_once credential add-uefi --kind=host --password="\$HOST_UEFI"
              add_once credential add-uefi --kind=dpu --password="\$DPU_UEFI"
              add_once credential add-host-factory-default --vendor=dell --username=root --password="\$HOST_FACTORY"
              add_once credential add-dpu-factory-default --model=bf3 --username=root --password="\$DPU_FACTORY"
              for number in \$(seq 1 "$dpu_count"); do
                mac=\$(printf '02:00:00:%02d:00:01' "\$number")
                "\$cli" credential add-bmc --kind=bmc-root --username=root \
                  --password="\$DPU_FACTORY" --mac-address="\$mac"
              done
          env:
            - name: API_URL
              value: "https://$api_hostname:443"
            - name: ROOT_CA_PATH
              value: /certs/ca.crt
            - name: CLIENT_CERT_PATH
              value: /certs/client.crt
            - name: CLIENT_KEY_PATH
              value: /certs/client.key
            - name: BMC_ROOT
              valueFrom: {secretKeyRef: {name: nico-local-credential-values, key: bmc-root}}
            - name: HOST_UEFI
              valueFrom: {secretKeyRef: {name: nico-local-credential-values, key: host-uefi}}
            - name: DPU_UEFI
              valueFrom: {secretKeyRef: {name: nico-local-credential-values, key: dpu-uefi}}
            - name: HOST_FACTORY
              valueFrom: {secretKeyRef: {name: nico-local-credential-values, key: host-factory}}
            - name: DPU_FACTORY
              valueFrom: {secretKeyRef: {name: nico-local-credential-values, key: dpu-factory}}
          volumeMounts:
            - name: client
              mountPath: /certs
              readOnly: true
EOF

if ! "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" wait \
  --for=condition=Complete job/nico-local-seed-credentials \
  -n "$namespace" --timeout=180s >/dev/null; then
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" logs \
    job/nico-local-seed-credentials -n "$namespace" >&2
  exit 1
fi

printf 'seeded disposable NICo-local BMC, UEFI, and factory credentials\n'
