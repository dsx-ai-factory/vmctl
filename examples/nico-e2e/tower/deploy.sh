#!/bin/bash
set -euo pipefail

. /etc/vm/environment
export KUBECONFIG=/etc/nico-tower/kubeconfig.yaml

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
      token: $NICO_TOWER_TOKEN
contexts:
  - name: nico-e2e
    context:
      cluster: nico-e2e
      user: tower
current-context: nico-e2e
EOF
chmod 0600 "$KUBECONFIG"

for attempt in $(seq 1 180); do
  nodes=$(kubectl get nodes -o json 2>/dev/null || true)
  if [ -n "$nodes" ] &&
    [ "$(jq '[.items[] | select(any(.status.conditions[]; .type == "Ready" and .status == "True"))] | length' <<<"$nodes")" -eq 3 ] &&
    [ "$(jq '.items | length' <<<"$nodes")" -eq 3 ]; then
    break
  fi
  if [ "$attempt" -eq 180 ]; then
    echo "timed out waiting for exactly three Ready Kubernetes nodes" >&2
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
sed -i 's/replicaCount: 3/replicaCount: 1/g' \
  /opt/nico/src/helm-prereqs/values/nico-rest.yaml
sed -i 's/TEMPORAL_INVENTORY_SCHEDULE: "@every 3m"/TEMPORAL_INVENTORY_SCHEDULE: "@every 10s"/' \
  /opt/nico/src/helm/rest/nico-rest-site-agent/values.yaml
sed -i \
  '/operators\/values\/vault.yaml/a\      - /opt/nico/lab-values/vault.yaml' \
  /opt/nico/src/helm-prereqs/helmfile.yaml
# Preserve upstream's "Install pg_trgm on nico_rest" block. NICo REST uses
# the operator-managed nico_rest database and its GIN migrations require it.
sed -i \
  's/NicoClient: successfully connected to server/CoreGrpcClient: Successfully connected to server/' \
  /opt/nico/src/helm-prereqs/setup.sh

cd /opt/nico/src/helm-prereqs
env \
  NICO_IMAGE_REGISTRY="$NICO_IMAGE_REGISTRY" \
  NICO_CORE_IMAGE_TAG="$NICO_CORE_IMAGE_TAG" \
  NICO_REST_IMAGE_TAG="$NICO_REST_IMAGE_TAG" \
  NICO_MANAGE_DEFAULT_STORAGE_CLASS=false \
  bash ./setup.sh \
  -y --skip-dpf --skip-flow \
  --core-values /opt/nico/lab-values/nico-core.yaml \
  --metallb-config /opt/nico/lab-values/metallb.yaml

kubectl wait --for=condition=Available deployment/nico-api \
  -n nico-system --timeout=15m
kubectl wait --for=condition=Available deployment/nico-bmc-proxy \
  -n nico-system --timeout=15m
kubectl wait --for=condition=Available deployment/nico-rest-api \
  -n nico-rest --timeout=15m
kubectl wait --for=condition=Available deployment/nico-rest-site-manager \
  -n nico-rest --timeout=15m
[ "$(kubectl get postgresql nico-pg-cluster -n postgres -o jsonpath='{.status.PostgresClusterStatus}')" = Running ]
[ "$(kubectl get statefulset vault -n vault -o jsonpath='{.status.readyReplicas}')" = 3 ]
[ "$(kubectl get service nico-api-external -n nico-system -o jsonpath='{.status.loadBalancer.ingress[0].ip}')" = 10.120.0.176 ]
test -z "$(kubectl get pvc -A --no-headers | awk '$3 != "Bound" {print}')"
curl -kfsS --connect-timeout 5 https://10.120.0.176/ >/dev/null

/opt/nico/bin/nico-vpc apply
