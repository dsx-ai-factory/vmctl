#!/bin/bash
set -euo pipefail

. /etc/vm/environment
export KUBECONFIG=/etc/nico-tower/kubeconfig.yaml
progress_file=/var/lib/nico-tower/progress

case "$NICO_TOWER_TOKEN" in
  (*[!0-9a-f]*|'')
    echo "NICO_TOWER_TOKEN must be a lowercase hexadecimal string" >&2
    exit 1
    ;;
esac
if [ "${#NICO_TOWER_TOKEN}" -ne 64 ]; then
  echo "NICO_TOWER_TOKEN must contain exactly 64 hexadecimal characters" >&2
  exit 1
fi

progress() {
  printf '%s\n' "$1" >"$progress_file"
}

progress configuring-kubernetes-access
install -d -m 0700 /etc/nico-tower
cat >"$KUBECONFIG" <<EOF
apiVersion: v1
kind: Config
clusters:
  - name: nico-e2e
    cluster:
      server: https://10.120.0.11:6443
      insecure-skip-tls-verify: true
users:
  - name: tower
    user:
      token: "$NICO_TOWER_TOKEN"
contexts:
  - name: nico-e2e
    context:
      cluster: nico-e2e
      user: tower
current-context: nico-e2e
EOF
chmod 0600 "$KUBECONFIG"
printf 'tower Kubernetes token fingerprint: %s\n' \
  "$(printf '%s' "$NICO_TOWER_TOKEN" | sha256sum | cut -c1-12)"

progress waiting-for-three-ready-kubernetes-nodes
for attempt in $(seq 1 40); do
  nodes=$(timeout 15s kubectl --request-timeout=10s get nodes -o json 2>/dev/null || true)
  if [ -n "$nodes" ] &&
    [ "$(jq '[.items[] | select(any(.status.conditions[]; .type == "Ready" and .status == "True"))] | length' <<<"$nodes")" -eq 3 ] &&
    [ "$(jq '.items | length' <<<"$nodes")" -eq 3 ]; then
    break
  fi
  if [ "$attempt" -eq 40 ]; then
    echo "timed out waiting for exactly three Ready Kubernetes nodes" >&2
    timeout 15s kubectl --request-timeout=10s get nodes -o wide >&2 || true
    timeout 15s kubectl --request-timeout=10s get pods -A --no-headers >&2 || true
    exit 1
  fi
  sleep 5
done

# The upstream nico-prereqs chart lives beside deployment scripts, operator
# CRDs, docs, and observability assets. Helm otherwise stores those unrelated
# files in its release Secret and exceeds Kubernetes' 3 MiB request limit.
cat >>/opt/nico/src/helm-prereqs/.helmignore <<'EOF'
.cache/
.config/
.kube/
.local/
operators/
observability/
keycloak/
values/
*.md
*.sh
helmfile.yaml
EOF

sed -i \
  -e 's/^siteName:.*/siteName: "nico-e2e"/' \
  -e 's/^  volumeSize: "10Gi"/  volumeSize: "2Gi"/' \
  -e '/^flow:/,/^[^ ]/ s/^  enabled: true/  enabled: false/' \
  /opt/nico/src/helm-prereqs/values.yaml
# Site Explorer validates the site-wide BMC credential and both site-default
# UEFI credentials before it scans any Redfish endpoint. The BMC guests can
# obtain leases before NICo Core is ready, so creating the BMC credential later
# through REST loses those fresh discovery candidates. Seed it before Core
# starts, using the same disposable password that the REST reconciliation below
# writes, and fill the upstream UEFI placeholders through the chart's supported
# Vault KV seeding path.
NICO_DPU_BOOTSTRAP_TOKEN="$NICO_DPU_BOOTSTRAP_TOKEN" python3 - <<'PY'
import json
import os
from pathlib import Path

path = Path('/opt/nico/src/helm-prereqs/values.yaml')
text = path.read_text()
kv_seeds = '  kvSeeds:\n'
if text.count(kv_seeds) != 1:
    raise SystemExit('expected one upstream Vault KV seed list')
site_root_password = os.environ['NICO_DPU_BOOTSTRAP_TOKEN'][:20]
site_root_seed = f'''  kvSeeds:
    ## Disposable lab site-wide BMC credential. It must exist before Core
    ## consumes the BMC DHCP discoveries emitted during cluster bootstrap.
    - path: "machines/bmc/site/root"
      data:
        UsernamePassword:
          username: "root"
          password: {json.dumps(site_root_password)}
'''
text = text.replace(kv_seeds, site_root_seed, 1)
replacements = {
    'password: ""          # SITE SECRET: your DPU UEFI password — populate per site':
        'password: "nico-e2e-dpu-uefi"  # disposable lab credential',
    'password: ""          # SITE SECRET: your host UEFI password — populate per site':
        'password: "nico-e2e-host-uefi" # disposable lab credential',
}
for old, new in replacements.items():
    if text.count(old) != 1:
        raise SystemExit(f'expected one upstream UEFI credential placeholder: {old}')
    text = text.replace(old, new, 1)
path.write_text(text)
PY
sed -i 's/replicaCount: 3/replicaCount: 1/g' \
  /opt/nico/src/helm-prereqs/values/nico-rest.yaml
sed -i 's/TEMPORAL_INVENTORY_SCHEDULE: "@every 3m"/TEMPORAL_INVENTORY_SCHEDULE: "@every 10s"/' \
  /opt/nico/src/helm/rest/nico-rest-site-agent/values.yaml
sed -i 's/TEMPORAL_INVENTORY_SCHEDULE: "@every 3m"/TEMPORAL_INVENTORY_SCHEDULE: "@every 10s"/' \
  /opt/nico/src/helm-prereqs/values/nico-site-agent.yaml
# A StatefulSet rollout can report Ready while the Postgres entrypoint is still
# running its initialization SQL against a temporary server. Keycloak's
# otherwise-idempotent CREATE DATABASE then races that SQL, kills the initial
# container on a duplicate database, and leaves the next kubectl exec aimed at
# a disappearing container. Wait for the entrypoint's completion marker before
# the supported Keycloak reconciliation script issues any SQL.
python3 - <<'PY'
from pathlib import Path

path = Path('/opt/nico/src/helm-prereqs/keycloak/setup.sh')
text = path.read_text()
marker = 'echo "  Ensuring keycloak database..."\n'
if text.count(marker) != 1:
    raise SystemExit('expected one upstream Keycloak database setup marker')
wait = r'''echo "  Waiting for REST Postgres initialization to finish..."
_PG_INIT_READY=false
for _i in $(seq 1 60); do
    _PG_POD="$(kubectl get pods -n postgres -l app=postgres \
        -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
    if [[ -n "${_PG_POD}" ]] && \
       kubectl wait -n postgres --for=condition=Ready "pod/${_PG_POD}" \
           --timeout=2s >/dev/null 2>&1 && \
       kubectl logs -n postgres "${_PG_POD}" 2>/dev/null \
           | grep -E "PostgreSQL init process complete|Skipping initialization" >/dev/null; then
        _PG_INIT_READY=true
        break
    fi
    sleep 2
done
if [[ "${_PG_INIT_READY}" != "true" ]]; then
    echo "REST Postgres did not finish initialization before Keycloak setup" >&2
    [[ -z "${_PG_POD:-}" ]] || kubectl logs -n postgres "${_PG_POD}" --tail=80 >&2 || true
    exit 1
fi
'''
path.write_text(text.replace(marker, wait + marker, 1))
PY
sed -i \
  '/operators\/values\/vault.yaml/a\      - /opt/nico/lab-values/vault.yaml' \
  /opt/nico/src/helm-prereqs/helmfile.yaml
# The upstream nico-prereqs post-sync hook waits forever when External Secrets
# cannot materialize nico-roots. Keep that production-facing boundary bounded
# so tower can publish the Kubernetes workload diagnostics instead of hanging
# inside helmfile until the outer deployment deadline.
python3 - <<'PY'
from pathlib import Path

path = Path('/opt/nico/src/helm-prereqs/helmfile.yaml')
text = path.read_text()
old = '            until kubectl get secret nico-roots -n nico-system &>/dev/null; do sleep 3; done\n            echo "nico-roots ready"'
new = '''            for attempt in $(seq 1 20); do
              if kubectl get secret nico-roots -n nico-system &>/dev/null; then
                echo "nico-roots ready"
                exit 0
              fi
              sleep 3
            done
            echo "timed out waiting for nico-roots secret" >&2
            exit 1'''
if old not in text:
    raise SystemExit('expected nico-roots hook was not found')
path.write_text(text.replace(old, new, 1))
PY
# Keep the lab's prereqs failure feedback bounded. The chart is intentionally
# not production-sized here, so a ten-minute Helm release wait only obscures
# the missing-secret diagnostics that tower can report directly.
python3 - <<'PY'
from pathlib import Path

path = Path('/opt/nico/src/helm-prereqs/helmfile.yaml')
text = path.read_text()
needle = '  - name: nico-prereqs\n    chart: "."\n'
start = text.index(needle)
timeout = text.index('    timeout: 600\n', start)
path.write_text(text[:timeout] + text[timeout:].replace('    timeout: 600\n', '    timeout: 120\n', 1))
PY
# Preserve upstream's "Install pg_trgm on nico_rest" block. NICo REST uses
# the operator-managed nico_rest database and its GIN migrations require it.
# Also consume the full log stream when verifying the Core connection. With
# pipefail enabled, grep -q can close its input after the match and turn
# kubectl's resulting broken pipe into a false connection failure.
sed -i \
  -e 's/NicoClient: successfully connected to server/CoreGrpcClient: Successfully connected to server/' \
  -e 's/grep -q "CoreGrpcClient: Successfully connected to server"/grep "CoreGrpcClient: Successfully connected to server" >\/dev\/null/' \
  /opt/nico/src/helm-prereqs/setup.sh
# The tower owns lifecycle and cleanup through `vm stack down`. Upstream's
# interactive EXIT trap can wait on /dev/tty after a failed unattended install,
# hiding the original error from the tower health endpoint.
sed -i "/^trap '_on_failure' EXIT$/d" \
  /opt/nico/src/helm-prereqs/setup.sh
sed -i 's/^helmfile sync -l name=nico-prereqs$/timeout 3m helmfile sync -l name=nico-prereqs/' \
  /opt/nico/src/helm-prereqs/setup.sh

cd /opt/nico/src/helm-prereqs
progress installing-nico-prerequisites-and-core
set +e
timeout --signal=TERM --kill-after=15s 45m env \
  NICO_IMAGE_REGISTRY="$NICO_IMAGE_REGISTRY" \
  NICO_CORE_IMAGE_TAG="$NICO_CORE_IMAGE_TAG" \
  NICO_REST_IMAGE_TAG="$NICO_REST_IMAGE_TAG" \
  NICO_MANAGE_DEFAULT_STORAGE_CLASS=false \
  bash ./setup.sh \
  -y --skip-dpf --skip-flow \
  --core-values /opt/nico/lab-values/nico-core.yaml \
  --metallb-config /opt/nico/lab-values/metallb.yaml
setup_status=$?
set -e
if [ "$setup_status" -ne 0 ]; then
  echo "ERROR: unattended NICo setup failed with status $setup_status"
  timeout 15s kubectl --request-timeout=10s get pods -A --no-headers 2>&1 |
    awk '{ split($3, ready, "/"); if (ready[1] != ready[2] || ($4 != "Running" && $4 != "Completed")) print "ERROR: non-ready workload: " $0 }' || true
  timeout 15s kubectl --request-timeout=10s get events -A \
    --field-selector type=Warning --sort-by=.lastTimestamp 2>&1 |
    tail -n 8 | sed 's/^/ERROR: recent warning: /' || true
  pod_refs=$(timeout 15s kubectl --request-timeout=10s get pods -A -o json 2>/dev/null |
    jq -r '.items[] | select(any(.status.containerStatuses[]?; .ready != true)) | [.metadata.namespace,.metadata.name] | @tsv' |
    head -n 8 || true)
  while IFS=$'\t' read -r namespace pod; do
    [ -n "$namespace" ] || continue
    timeout 15s kubectl --request-timeout=10s logs -n "$namespace" "$pod" \
      --all-containers --tail=8 --prefix 2>&1 |
      sed "s|^|ERROR: workload log $namespace/$pod: |" || true
  done <<<"$pod_refs"
  exit "$setup_status"
fi

progress checking-nico-core-deployments
progress waiting-for-nico-api
timeout 4m kubectl wait --for=condition=Available deployment/nico-api \
  -n nico-system --timeout=3m
progress waiting-for-nico-bmc-proxy
timeout 4m kubectl wait --for=condition=Available deployment/nico-bmc-proxy \
  -n nico-system --timeout=3m
progress waiting-for-nico-dhcp
timeout 4m kubectl wait --for=condition=Available deployment/nico-dhcp \
  -n nico-system --timeout=3m
# A crash-looping Kea process can make the Deployment briefly Available before
# its first exit. Require the actual DHCP container to stay Ready without a
# restart for thirty seconds so the BMC discovery path cannot race that edge.
for attempt in $(seq 1 6); do
  dhcp_pods=$(timeout 15s kubectl --request-timeout=10s get pods \
    -n nico-system -l app.kubernetes.io/name=nico-dhcp -o json)
  jq -e '
    (.items | length) == 1 and
    all(.items[].status.containerStatuses[]?; .ready == true and .restartCount == 0)
  ' <<<"$dhcp_pods" >/dev/null || {
    echo "nico-dhcp did not remain Ready without restarts" >&2
    timeout 15s kubectl --request-timeout=10s logs deployment/nico-dhcp \
      -n nico-system --all-containers --tail=40 >&2 || true
    exit 1
  }
  sleep 5
done
progress waiting-for-nico-dns
timeout 4m kubectl rollout status statefulset/nico-dns \
  -n nico-system --timeout=3m
progress waiting-for-nico-unbound
timeout 4m kubectl rollout status deployment/nico-unbound \
  -n nico-system --timeout=3m
progress waiting-for-nico-ntp
timeout 4m kubectl rollout status statefulset/nico-ntp \
  -n nico-system --timeout=3m
progress waiting-for-nico-pxe
timeout 4m kubectl wait --for=condition=Available deployment/nico-pxe \
  -n nico-system --timeout=3m
progress checking-nico-rest-deployments
progress waiting-for-nico-rest-api
timeout 4m kubectl wait --for=condition=Available deployment/nico-rest-api \
  -n nico-rest --timeout=3m
progress waiting-for-nico-rest-site-manager
timeout 4m kubectl wait --for=condition=Available deployment/nico-rest-site-manager \
  -n nico-rest --timeout=3m

progress checking-nico-postgresql
timeout 6m kubectl wait postgresql/nico-pg-cluster -n postgres \
  --for=jsonpath='{.status.PostgresClusterStatus}'=Running --timeout=5m
progress reconciling-nico-vault-unseal
timeout 15m bash ./unseal_vault.sh
progress checking-nico-vault
timeout 6m kubectl wait statefulset/vault -n vault \
  --for=jsonpath='{.status.readyReplicas}'=3 --timeout=5m
progress checking-nico-service-addresses
timeout 6m kubectl wait service/nico-api-external -n nico-system \
  --for=jsonpath='{.status.loadBalancer.ingress[0].ip}'=10.120.0.176 --timeout=5m
timeout 6m kubectl wait service/nico-dhcp-external -n nico-system \
  --for=jsonpath='{.status.loadBalancer.ingress[0].ip}'=10.121.0.160 --timeout=5m
timeout 6m kubectl wait service/unbound-external-udp -n nico-system \
  --for=jsonpath='{.status.loadBalancer.ingress[0].ip}'=10.121.0.161 --timeout=5m
timeout 6m kubectl wait service/unbound-external-tcp -n nico-system \
  --for=jsonpath='{.status.loadBalancer.ingress[0].ip}'=10.121.0.161 --timeout=5m
timeout 6m kubectl wait service/nico-ntp-external-0 -n nico-system \
  --for=jsonpath='{.status.loadBalancer.ingress[0].ip}'=10.121.0.162 --timeout=5m
timeout 6m kubectl wait service/nico-pxe-external -n nico-system \
  --for=jsonpath='{.status.loadBalancer.ingress[0].ip}'=10.121.0.163 --timeout=5m
progress checking-dpu-compatibility-dns
for record_spec in \
  carbide-api.forge=10.120.0.176 \
  carbide-pxe.forge=10.121.0.163 \
  carbide-ntp.forge=10.121.0.162 \
  unbound.forge=10.121.0.161; do
  record=${record_spec%%=*}
  expected=${record_spec#*=}
  resolved=false
  for attempt in $(seq 1 30); do
    answer=$(timeout 15s kubectl --request-timeout=10s exec \
      -n nico-system deployment/nico-unbound -- \
      drill @127.0.0.1 "$record" A 2>/dev/null || true)
    if grep -Fq "$expected" <<<"$answer"; then
      resolved=true
      break
    fi
    sleep 2
  done
  if [[ "$resolved" != true ]]; then
    echo "NICo compatibility DNS did not resolve $record to $expected" >&2
    printf '%s\n' "$answer" >&2
    exit 1
  fi
done
progress checking-nico-storage
test -z "$(timeout 15s kubectl --request-timeout=10s get pvc -A --no-headers | awk '$3 != "Bound" {print}')"
progress probing-nico-api
curl -kfsS --connect-timeout 5 --max-time 20 https://10.120.0.176/ >/dev/null

progress discovering-guest-managed-hosts
/opt/nico/bin/nico-agent-enroll

progress complete
