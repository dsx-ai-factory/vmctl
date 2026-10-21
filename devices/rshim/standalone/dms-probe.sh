#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Diagnostic probe only: successful execution does not qualify provisioning.
set -euo pipefail
readonly fixture=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
readonly artifacts=${1:?usage: dms-probe.sh artifacts pinned-hostdriver.tar pinned-rshim-binary [official-bfb] [stage|activate]}
readonly archive=${2:?pinned hostdriver archive required}
readonly release_binary=${3:?pinned rshim binary required}
readonly official_bfb=${4:-}
readonly mode=${5:-stage}
case "$mode" in
    stage) readonly stack="$fixture/siblings.yaml" ;;
    activate)
        if [[ -z $official_bfb ]]; then echo 'Activation requires the pinned official BFB.' >&2; exit 2; fi
        readonly stack="$fixture/siblings-boot.yaml"
        ;;
    *) echo 'Mode must be stage or activate.' >&2; exit 2 ;;
esac
mkdir -p "$artifacts"
cleanup() {
    local status=$?
    trap - EXIT
    if ! vm shell rshim-host -- sudo docker logs rshim-dms-probe >"$artifacts/dms.log" 2>&1; then echo 'Could not collect DMS log.' >&2; fi
    if ! vm shell rshim-host -- sudo journalctl -u rshim-discovery --no-pager >"$artifacts/rshim.log" 2>&1; then echo 'Could not collect RShim log.' >&2; fi
    if [[ $mode == activate ]]; then
        if ! vm cp rshim-host:/tmp/rshim-activation-console.txt "$artifacts/console.txt"; then echo 'Could not collect activation console.' >&2; fi
        for target in rshim-dpu-a rshim-dpu-b; do
            if ! vm logs "$target" >"$artifacts/$target-serial.log" 2>&1; then echo "Could not collect $target serial log." >&2; fi
        done
    fi
    if vm inspect rshim-host >"$artifacts/host.json"; then
        if ! python3 - "$artifacts/host.json" "$artifacts/qemu.log" <<'PY'
import json, pathlib, shutil, sys
m=json.loads(pathlib.Path(sys.argv[1]).read_text())
shutil.copyfile(m["runtime"]["log_path"],sys.argv[2])
PY
        then echo 'Could not collect native log.' >&2; fi
    fi
    if ! vm stack down --force -f "$stack"; then status=1; fi
    exit "$status"
}
trap cleanup EXIT
vm stack up -f "$stack"
vm cp "$release_binary" rshim-host:/tmp/rshim-release
vm cp "$fixture/prepare-release.sh" rshim-host:/tmp/rshim-prepare.sh
vm shell rshim-host -- sudo bash /tmp/rshim-prepare.sh >"$artifacts/prepare.log" 2>&1
vm shell rshim-host -- sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends docker.io >"$artifacts/docker-install.log" 2>&1
vm cp "$archive" rshim-host:/tmp/hostdriver.tar
vm shell rshim-host -- sudo bash -se >"$artifacts/docker-load.log" 2>&1 <<'LOAD'
set -euo pipefail
docker load -i /tmp/hostdriver.tar
rm /tmp/hostdriver.tar
LOAD
python3 "$fixture/negative-bfb.py" >"$artifacts/records.bfb"
vm cp "$artifacts/records.bfb" rshim-host:/tmp/records.bfb
if [[ $mode == activate ]]; then
    vm cp "$fixture/dms-activate.sh" rshim-host:/tmp/rshim-dms-activate.sh
    vm cp "$fixture/activation-console.py" rshim-host:/tmp/rshim-activation-console.py
    vm cp "$fixture/virtio-install.cfg" rshim-host:/tmp/rshim-virtio-install.cfg
fi
if [[ -n $official_bfb ]]; then
    python3 - "$official_bfb" <<'VERIFY'
import hashlib, sys
with open(sys.argv[1], 'rb') as image:
    digest = hashlib.file_digest(image, 'sha256').hexdigest()
assert digest == '691173d8fa6926f79549683ce885347fdf0eee686b3eb54bd176af7b078bf8d1', digest
VERIFY
    vm cp "$official_bfb" rshim-host:/tmp/official.bfb
fi
vm shell rshim-host -- sudo bash -se >"$artifacts/probe.log" 2>&1 <<'GUEST'
set -euo pipefail
# The guest's containerd image store retains the platform manifest digest.
# Verify the exact pinned artifact rather than selecting the first loaded image.
image_id=sha256:76a0646200c4f9092a5267f6ea82c723f3d609b588c8181155ea9022ee6c9da9
docker image inspect "$image_id" --format '{{.Id}}'
docker run -d --name rshim-dms-probe --privileged --network host --tmpfs /tmp:rw,size=8g \
    -v /dev:/dev -v /sys:/sys \
    --entrypoint /opt/mellanox/doca/services/dms/dmsd "$image_id" \
    --bind_address 127.0.0.1:9339 --target_pci 0000:08:00,0000:09:00 \
    --auth cert --tls_enabled=false -exec_timeout 1800 \
    -disable_unbind_at_activate -reboot_status_check none -v 99
sleep 5
docker inspect --format '{{.State.Status}} {{.State.ExitCode}}' rshim-dms-probe
timeout 60 docker exec rshim-dms-probe /opt/mellanox/doca/services/dms/dmsc \
    --insecure --address 127.0.0.1:9339 --target 0000:08:00 \
    get --path /nvidia/mode/config/mode
# This fixture contains valid record CRCs but no bootable firmware. Stage only;
# do not activate or claim that it can provision an OS.
docker exec -i rshim-dms-probe sh -c 'cat > /tmp/probe.bfb' < /tmp/records.bfb
status=0
timeout 60 docker exec rshim-dms-probe /opt/mellanox/doca/services/dms/dmsc \
    --insecure --address 127.0.0.1:9339 --target 0000:08:00 \
    os install --pkg /tmp/probe.bfb --version probe.bfb >/tmp/dms-negative-install.log 2>&1 || status=$?
cat /tmp/dms-negative-install.log
printf 'NEGATIVE_CLIENT_EXIT_STATUS=%s\n' "$status"
docker logs rshim-dms-probe >/tmp/dms-negative-server.log 2>&1
python3 - <<'PYCODE'
import pathlib
# This released client sometimes exits zero before publishing its RPC error.
# Require the actual server's rejection; exit status alone is not acceptance.
text = pathlib.Path('/tmp/dms-negative-server.log').read_text()
assert 'Integrity Check return false on file: /tmp/dms/probe.bfb' in text
PYCODE
if [[ -f /tmp/official.bfb ]]; then
    docker exec -i rshim-dms-probe sh -c 'cat > /tmp/official.bfb' < /tmp/official.bfb
    rm /tmp/official.bfb
    timeout 300 docker exec rshim-dms-probe /opt/mellanox/doca/services/dms/dmsc \
        --insecure --address 127.0.0.1:9339 --target 0000:08:00 \
        os install --pkg /tmp/official.bfb --version official.bfb
    docker logs rshim-dms-probe >/tmp/dms-positive-server.log 2>&1
    python3 - <<'POSITIVE'
import pathlib
text = pathlib.Path('/tmp/dms-positive-server.log').read_text()
assert '/tmp/dms/official.bfb' in text
assert 'Integrity Check File output: true' in text
assert 'Integrity Check return false on file: /tmp/dms/official.bfb' not in text
POSITIVE
    echo OFFICIAL_BFB_STAGING_INTEGRITY_PASSED
    if [[ -f /tmp/rshim-dms-activate.sh ]]; then
        bash /tmp/rshim-dms-activate.sh
    fi
fi
GUEST
printf 'DMS_MODE_QUERY_AND_INVALID_BFB_REJECTION_PASSED\n'
