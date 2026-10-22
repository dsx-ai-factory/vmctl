#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
vm shell rshim-dpf-dpu-cp -- sudo bash -se <<'GUEST'
set -euo pipefail
umask 077
if ! python3 - <<'PY'
import ssl, sys
cert=ssl._ssl._test_decode_cert('/etc/kubernetes/pki/apiserver.crt')
sys.exit(0 if ('DNS','localhost') in cert.get('subjectAltName',[]) else 1)
PY
then
    # The upstream test client uses localhost after establishing port-forward.
    # Retain the existing CA and credentials; only add that server DNS name.
    backup=$(mktemp -d)
    cp /etc/kubernetes/pki/apiserver.crt /etc/kubernetes/pki/apiserver.key "$backup/"
    rm /etc/kubernetes/pki/apiserver.crt /etc/kubernetes/pki/apiserver.key
    if ! kubeadm init phase certs apiserver --apiserver-advertise-address=192.168.50.11 --apiserver-cert-extra-sans=localhost; then
        cp "$backup/apiserver.crt" "$backup/apiserver.key" /etc/kubernetes/pki/
        rm -rf -- "$backup"
        exit 1
    fi
    rm -rf -- "$backup"
    python3 - <<'PY'
import hashlib, os, pathlib, yaml
p=pathlib.Path('/etc/kubernetes/manifests/kube-apiserver.yaml')
pod=yaml.safe_load(p.read_text())
pod['metadata'].setdefault('annotations',{})['vmctl.test/api-certificate']=hashlib.sha256(pathlib.Path('/etc/kubernetes/pki/apiserver.crt').read_bytes()).hexdigest()
staged=p.parent.parent/'rshim-apiserver.tmp'
staged.write_text(yaml.safe_dump(pod))
os.replace(staged,p)
PY
fi
python3 - <<'PY'
import subprocess, time
for attempt in range(60):
    result=subprocess.run(['kubectl','--kubeconfig=/etc/kubernetes/admin.conf','--server=https://127.0.0.1:6443','--tls-server-name=localhost','--request-timeout=3s','get','--raw=/readyz'],capture_output=True,text=True)
    if result.returncode==0 and result.stdout.strip()=='ok':
        break
    time.sleep(2)
else:
    raise RuntimeError('DPU API did not become ready after certificate configuration: '+result.stderr)
PY
GUEST
vm cp "$fixture/api-forwarder.yaml" rshim-dpf-management:/tmp/rshim-api-forwarder.yaml
vm shell rshim-dpf-management -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf apply -f /tmp/rshim-api-forwarder.yaml
vm shell rshim-dpf-management -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf -n dpf-operator-system rollout status deployment/rshim-dpu-api-forwarder --timeout=180s
