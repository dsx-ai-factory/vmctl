#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run in a fresh management guest. The caller has verified the release archive.
set -euo pipefail
export KUBECONFIG=/etc/kubernetes/admin.conf
if helm status dpf-operator -n dpf-operator-system >/dev/null 2>&1; then
    echo 'The previous-release baseline requires a fresh management cluster.' >&2
    exit 1
fi
kubectl get crd -o json | python3 -c '
import json, sys
names = [item["metadata"]["name"] for item in json.load(sys.stdin)["items"]
         if item["spec"]["group"].endswith("dpu.nvidia.com")]
if names:
    raise RuntimeError("baseline requires no existing DPF CRDs: " + ", ".join(names))
'
source /usr/share/dpf/versions.env
[[ $DPF_VERSION == v26.4.0 ]] || { echo "Upgrade fixture expects v26.4.0, found $DPF_VERSION." >&2; exit 1; }
# The old operator uses its own chart, while shared monitoring, test registry
# and the later Helm upgrade require the current release's source as well.
curl -fL --retry 3 https://github.com/NVIDIA/doca-platform/archive/refs/tags/v26.4.0.tar.gz \
    -o /tmp/rshim-dpf-current.tar.gz
bash /tmp/rshim-stage-upgrade-sources.sh /tmp/rshim-dpf-previous.tar.gz \
    /tmp/rshim-dpf-current.tar.gz /usr/share/dpf/source
rm /tmp/rshim-dpf-current.tar.gz /tmp/rshim-dpf-previous.tar.gz
umask 077
backup=$(mktemp)
cp /usr/share/dpf/versions.env "$backup"
restore() { cp "$backup" /usr/share/dpf/versions.env; rm -f "$backup"; }
trap restore EXIT
# The existing installers read this file themselves. Restore the current
# release afterwards so the unchanged v26.4 test runner and fixtures are used.
python3 - <<'PY'
import pathlib, re
path = pathlib.Path('/usr/share/dpf/versions.env')
text, count = re.subn(r'^DPF_VERSION=.*$', 'DPF_VERSION=v25.10.1', path.read_text(), flags=re.M)
if count != 1:
    raise ValueError('expected exactly one DPF_VERSION assignment')
path.write_text(text)
PY
bash /tmp/dpf-install-operator.sh
bash /tmp/dpf-install-discovery.sh
