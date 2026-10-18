#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
# Run the public verifier in an isolated example tree, never against a saved lab.
mkdir -p "$fixture/example/tests/vendor-flint"
cp "$example_dir/verify-flint.sh" "$example_dir/topology.sh" \
  "$example_dir/guest-dpu-kubectl.sh" "$fixture/example/"
cp "$example_dir/tests/vendor-flint/guest.sh" "$fixture/example/tests/vendor-flint/"
example_dir=$fixture/example
cat >"$fixture/vm" <<'PY'
#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
if args[-1] == 'hostname':
    print('node-' + args[1].rsplit('-', 1)[1])
elif 'get' in args and 'pods' in args:
    items = [{'metadata':{'name':f'agent-{n}'},'spec':{'nodeName':f'node-{n}', 'initContainers':[{'name':'nico-dpu-agent-init','image':'vendor-mft'}], 'containers':[{'name':'nico-dpu-agent','image':'vendor-mft'}]},'status':{'containerStatuses':[{'name':'nico-dpu-agent','ready':True}],'initContainerStatuses':[{'name':'nico-dpu-agent-init','state':{'terminated':{'exitCode':0}}}]}} for n in range(1, int(os.environ['NICO_LOCAL_HOST_COUNT'])+1)]
    if os.environ.get('FLINT_TEST_CASE') == 'missing': items.pop()
    if os.environ.get('FLINT_TEST_CASE') == 'rollout': items += items[:1]
    print(json.dumps({'items':items}))
elif args[-1] == '/data/hw_output.json':
    number = next(a for a in args if a.startswith('agent-')).rsplit('-', 1)[1]
    if os.environ.get('FLINT_TEST_CASE') == 'mismatch': number = '99'
    print(json.dumps({'dpu_info':{'factory_mac_address':f'02aabbcc{int(number):02x}00', 'firmware_version':'1.0.0000', 'firmware_date':'3.10.2026'}}))
elif 'bash' in args:
    number = (next((a for a in args if a.startswith('agent-')), args[1])).rsplit('-',1)[1]
    if os.environ.get('FLINT_TEST_CASE') == 'mismatch' and 'exec' in args: number = '99'
    print(f'Base MAC: 02aabbcc{int(number):02x}00 256\nFW Version: 1.0.0000\nFW Release Date: 3.10.2026')
else:
    raise SystemExit('unexpected mock invocation')
PY
chmod +x "$fixture/vm"
export VM_BIN="$fixture/vm"
export NICO_LOCAL_HOST_COUNT=2
bash "$example_dir/verify-flint.sh"
FLINT_TEST_CASE=rollout bash "$example_dir/verify-flint.sh" >"$fixture/output"
for scenario in missing mismatch; do
  if FLINT_TEST_CASE=$scenario bash "$example_dir/verify-flint.sh" >"$fixture/output" 2>&1; then
    echo "Vendor Flint verifier accepted $scenario" >&2
    exit 1
  fi
done
echo 'Vendor Flint verifier rejects missing agents and mismatched device identity'
