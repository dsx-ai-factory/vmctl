#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Keep released templates/images; select the shared admin interface using the
# chart's supported Flannel args and Multus plugin search directory values.
# Each VM has the same private NAT IP and uses the kernel OVS datapath.
set -euo pipefail
fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
baseline=${1:-v26.4.0}
case "$baseline" in v26.4.0|v25.10.1) ;; *) echo "Unsupported baseline: $baseline" >&2; exit 2 ;; esac
vm cp "$fixture/platform-config.py" rshim-dpf-management:/tmp/rshim-platform-config.py
vm shell rshim-dpf-management -- sudo bash -se -- "$baseline" <<'GUEST'
set -euo pipefail
umask 077
charts=$(mktemp -d)
trap 'rm -rf -- "$charts"' EXIT
versions=v26.4.0
if [[ $1 == v25.10.1 ]]; then versions="$versions v25.10.1"; fi
for version in $versions; do
    case "$version" in
        v26.4.0) digest=2ebadc697b8c61b36726e58ebd08daf8880f25606ca38d5bfb1c575c9c66c867 ;;
        v25.10.1) digest=f77cf5ddd5f1383e38ef51f60029a21af3d2258bd15ec0e8861ba24c7dbf56db ;;
    esac
    work="$charts/$version"
    mkdir "$work"
    helm pull dpu-networking --repo https://helm.ngc.nvidia.com/nvidia/doca --version "$version" --destination "$work"
    printf '%s  %s\n' "$digest" "$work/dpu-networking-$version.tgz" | sha256sum -c -
    tar -xzf "$work/dpu-networking-$version.tgz" -C "$work"
    python3 - "$work/dpu-networking/values.yaml" "$version" <<'PY'
import importlib.util, pathlib, sys, yaml
spec = importlib.util.spec_from_file_location('platform', '/tmp/rshim-platform-config.py')
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
path = pathlib.Path(sys.argv[1])
values = yaml.safe_load(path.read_text())
module.prepare_networking_chart(values)
path.write_text(yaml.safe_dump(values, sort_keys=False))
path = path.parent / 'charts/multus/values.yaml'
values = yaml.safe_load(path.read_text())
module.prepare_multus_chart(values)
path.write_text(yaml.safe_dump(values, sort_keys=False))
# Give the installed DPU the same CNI configuration before kubelet first runs.
# Retain both versions for the later configure.py call during a DPF upgrade.
bootstrap = pathlib.Path('/var/lib/dpf/rshim-profile')
bootstrap.mkdir(mode=0o700, parents=True, exist_ok=True)
(bootstrap / f'multus-{sys.argv[2]}.conf').write_text(
    values['multusDaemonConfig']['daemonConfigJson'] + '\n')
PY
    helm package "$work/dpu-networking" --destination "$work"
    helm template rshim-network "$work/dpu-networking-$version.tgz" --set flannel.enabled=true --set multus.enabled=true >"$work/rendered.yaml"
    python3 - "$work/rendered.yaml" <<'PY'
import json, pathlib, sys, yaml
objects = list(yaml.safe_load_all(pathlib.Path(sys.argv[1]).read_text()))
daemon = next(o for o in objects if o and o['kind'] == 'DaemonSet' and o['metadata']['name'] == 'kube-flannel-ds')
container = next(c for c in daemon['spec']['template']['spec']['containers'] if c['name'] == 'kube-flannel')
assert '--iface-can-reach=192.168.50.11' in container['command'], container['command']
configs = [json.loads(o['data']['daemon-config.json']) for o in objects
           if o and o['kind'] == 'ConfigMap' and 'daemon-config.json' in o.get('data', {})]
assert len(configs) == 1, configs
assert configs[0]['binDir'] == '/usr/local/libexec/rshim-cni', configs
PY
    helm push "$work/dpu-networking-$version.tgz" oci://192.168.50.10:5000/rshim-tests
done
GUEST
