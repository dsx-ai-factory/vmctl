#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Deployment-local upstream test artifacts; removing management removes storage.
set -euo pipefail
images=${1:?usage: install-registry.sh source-built-test-images-directory}
(cd "$images" && sha256sum -c SHA256SUMS)
vm cp "$images/images.tar" rshim-dpf-management:/tmp/rshim-test-images.tar
vm shell rshim-dpf-management -- sudo bash -se <<'GUEST'
set -euo pipefail
umask 077
export KUBECONFIG=/etc/kubernetes/admin.conf
source /usr/share/dpf/versions.env
registry=192.168.50.10:5000
install -d -m 0700 /var/lib/dpf/test-registry/tls /var/lib/dpf/test-registry/data
if ! test -f /var/lib/dpf/test-registry/tls/server.crt; then
    openssl req -x509 -newkey rsa:3072 -nodes -days 7 \
        -subj /CN=rshim-disposable-registry \
        -addext 'subjectAltName=IP:192.168.50.10' \
        -addext 'basicConstraints=critical,CA:TRUE' \
        -keyout /var/lib/dpf/test-registry/tls/server.key \
        -out /var/lib/dpf/test-registry/tls/server.crt
fi
install -m 0644 /var/lib/dpf/test-registry/tls/server.crt /usr/local/share/ca-certificates/rshim-registry.crt
update-ca-certificates
kubectl apply -f - <<'YAML'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: rshim-test-registry
  namespace: dpf-operator-system
spec:
  replicas: 1
  selector:
    matchLabels: {app: rshim-test-registry}
  template:
    metadata:
      labels: {app: rshim-test-registry}
    spec:
      nodeSelector: {kubernetes.io/hostname: management}
      hostNetwork: true
      containers:
        - name: registry
          image: registry:2.8.3
          env:
            - {name: REGISTRY_HTTP_ADDR, value: '192.168.50.10:5000'}
            - {name: REGISTRY_HTTP_TLS_CERTIFICATE, value: /tls/server.crt}
            - {name: REGISTRY_HTTP_TLS_KEY, value: /tls/server.key}
          volumeMounts:
            - {name: data, mountPath: /var/lib/registry}
            - {name: tls, mountPath: /tls, readOnly: true}
          readinessProbe:
            httpGet: {host: 192.168.50.10, path: /v2/, port: 5000, scheme: HTTPS}
      volumes:
        - name: data
          hostPath: {path: /var/lib/dpf/test-registry/data, type: Directory}
        - name: tls
          hostPath: {path: /var/lib/dpf/test-registry/tls, type: Directory}
YAML
kubectl -n dpf-operator-system rollout status deployment/rshim-test-registry --timeout=180s
ctr -n k8s.io images import /tmp/rshim-test-images.tar
for image in dpf-e2e-dummydpuservice dpf-e2e-netutils; do
    ctr -n k8s.io images tag --force "nvcr.io/0494871591892252/devtech-core/$image:$DPF_VERSION" "$registry/rshim-tests/$image:$DPF_VERSION"
    ctr -n k8s.io images push --local --tlscacert /var/lib/dpf/test-registry/tls/server.crt \
        --platform linux/arm64 "$registry/rshim-tests/$image:$DPF_VERSION"
done
rm /tmp/rshim-test-images.tar
chart=$(mktemp -d)
trap 'rm -rf -- "$chart"' EXIT
cp -a "/usr/share/dpf/source/doca-platform-${DPF_VERSION#v}/dpuservices/dummydpuservice/chart/." "$chart/"
python3 - "$chart/values.yaml" "$registry" "$DPF_VERSION" <<'PY'
import pathlib, sys, yaml
p = pathlib.Path(sys.argv[1])
values = yaml.safe_load(p.read_text())
values['image']['repository'] = sys.argv[2] + '/rshim-tests/dpf-e2e-dummydpuservice'
values['image']['tag'] = sys.argv[3]
p.write_text(yaml.safe_dump(values, sort_keys=False))
PY
helm package "$chart" --version "$DPF_VERSION" --app-version "$DPF_VERSION" --destination "$chart"
helm push "$chart/dummydpuservice-chart-$DPF_VERSION.tgz" "oci://$registry/rshim-tests"
# Argo CD runs in its own container trust store. Scope this exception to the
# disposable registry; the DPU OS receives the public certificate below.
kubectl -n dpf-operator-system create secret generic rshim-test-charts \
    --from-literal=type=helm --from-literal=enableOCI=true --from-literal=insecure=true \
    --from-literal=url="$registry/rshim-tests" --dry-run=client -o yaml | kubectl apply -f -
kubectl -n dpf-operator-system label secret rshim-test-charts argocd.argoproj.io/secret-type=repository --overwrite
curl --fail --silent --show-error "https://$registry/v2/"
GUEST
