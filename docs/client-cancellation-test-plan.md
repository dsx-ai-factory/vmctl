<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Reproduce client cancellation and image-build failures

Use this guide to verify that foreground work ends when its client disappears,
force control interrupts a graceful wait, and failed image builds retain useful
diagnostics. Run it on a dedicated Linux test host with the candidate `vm`
installed in `PATH` and its matching user daemon running. The host can be a
physical machine or a VM; the way you access it does not affect these checks.

## Prerequisites and candidate verification

Prepare the host using the [installation instructions](../README.md#development),
[host requirements](host-setup.md), and [user daemon setup](runtime-daemon.md).
The reproductions require Bash, Python 3, ripgrep, standard Linux command-line
tools, and the image-build dependencies checked by `vm doctor`. Source-level
regression tests also require the repository's Go toolchain.

Run as a normal user so commands exercise the daemon request path. Start a Bash
shell in the checkout under test and use that same shell for all sections; later
commands reuse variables created earlier. Stop on unexpected failures. Expected
nonzero exits are described next to their commands.

The automated tests and file-source recipes require no running guest or KVM.
Optional guest checks require readable, writable `/dev/kvm`; nested
virtualization is needed only when the test host itself is a VM.

```sh
cancel_repo=$(pwd -P)
test -f "$cancel_repo/go.mod"
vm doctor

command -v vm
systemctl --user show vm-daemon.service -p MainPID -p ExecStart
cancel_daemon_pid=$(systemctl --user show vm-daemon.service -p MainPID --value)
test "$cancel_daemon_pid" -gt 0
sha256sum "$(command -v vm)" "/proc/$cancel_daemon_pid/exe"
```

The two checksums must match. Resolve a failed doctor check or client/daemon
mismatch before continuing. All stateful commands below use that matching
installed client through `PATH` and a dedicated test state directory.

For a baseline comparison, run the failure and disconnect checks against the
previous version in a separate test environment. Save its version, client
output, worker process observations, and daemon journal, then compare those
results with the candidate run.

## Run the regression tests

```sh
cd "$cancel_repo"
go test -race \
  ./internal/vmd ./internal/app ./internal/cli ./internal/lifecycle \
  ./internal/state ./internal/stack ./internal/build \
  ./internal/clients/packer ./internal/subprocess ./internal/image \
  ./internal/clients/scp/... ./internal/machinecopy ./internal/host ./internal/hostcheck
go test -p 2 -timeout 15m -tags recoverytest \
  ./internal/lifecycle ./internal/app ./internal/cli \
  ./internal/clients/scp/... ./internal/recoverymatrix
```

Both commands must pass. In particular, the tests cover disconnects while
registering state, waiting for state access, and writing to a blocked output
pipe; busy log following; canceled stack creation and bounded cleanup; scoped
Packer output; and force control during a graceful restart. The lifecycle
tests also assert that a canceled foreground restart is not resumed during
reconciliation, while acknowledged daemon-owned restart intent is preserved.
The copy tests preserve both transfer directions, path handling, SCP exit
status, and retry behavior after cancellation.

## Reproduce a useful build failure without starting a guest

These recipes use the same built-in file source and shell-local
post-processor pattern as the integration fixtures. They deliberately fail
before image publication and do not invoke a hypervisor or disk tool.

```sh
umask 077
cancel_work=$(mktemp -d "$HOME/vmctl-cancellation.XXXXXX")
cancel_state="$cancel_work/state"
unset VM_SUBCOMMAND_DEBUG_DIR
mkdir -p "$cancel_work/fail/output" "$cancel_work/preflight"

cat > "$cancel_work/fail/Image.pkr.hcl" <<'HCL'
packer {
  required_version = ">= 1.14.0"
}
variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}
variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}
source "file" "failure" {
  content = "cancellation test seed\n"
  target  = "output/seed"
}
build {
  sources = ["source.file.failure"]
  post-processors {
    post-processor "shell-local" {
      inline = [
        "printf 'VMCTL_EXPECTED_BUILD_FAILURE: nested command stderr\\n' >&2",
        "exit 42"
      ]
    }
  }
}
HCL

if vm --state-dir "$cancel_state" image build --no-cache \
  -t cancellation/failure "$cancel_work/fail" \
  > "$cancel_work/build.stdout" 2> "$cancel_work/build.stderr"; then
  printf 'FAIL: the fixture unexpectedly succeeded\n' >&2
else
  printf 'Expected build failure, exit %s\n' "$?"
fi
cat "$cancel_work/build.stdout" "$cancel_work/build.stderr"
rg 'VMCTL_EXPECTED_BUILD_FAILURE' "$cancel_work/build.stdout" "$cancel_work/build.stderr"
rg 'phase:|failing command:|failure bundle:' "$cancel_work/build.stderr"
find "$cancel_state/failures/image-build" -maxdepth 1 -type f -name '*.log' -print
```

Expect the nested error text in the client output, followed by one terminal
structured diagnostic identifying the build phase, failing Packer command,
and an existing failure-bundle path. The bundle must contain the failing
command and nested output even though the debug environment variable is
unset. The recipe's exit 42 need not equal the CLI's exit status: Packer and
the CLI have their own exit-code contracts.

Exercise a failure before any subprocess by using the empty recipe directory:

```sh
if vm --state-dir "$cancel_state" image build \
  -t cancellation/preflight "$cancel_work/preflight" \
  > "$cancel_work/preflight.stdout" 2> "$cancel_work/preflight.stderr"; then
  printf 'FAIL: missing Image.pkr.hcl unexpectedly succeeded\n' >&2
else
  printf 'Expected preflight failure, exit %s\n' "$?"
fi
cat "$cancel_work/preflight.stderr"
vm --state-dir "$cancel_state" image list
```

Expect a missing-entrypoint diagnostic and an existing failure-bundle path.
Neither failed tag should be published. Invalid command-line syntax rejected
before application dispatch is outside the image-build bundle boundary.

## Disconnect a build client and check its subprocesses

Create a second recipe that records its shell and child process IDs before
waiting. Its ready marker establishes that cancellation happens during work.

```sh
mkdir -p "$cancel_work/disconnect/output"
cp "$cancel_work/fail/Image.pkr.hcl" "$cancel_work/disconnect/Image.pkr.hcl"
python3 - "$cancel_work/disconnect/Image.pkr.hcl" <<'PY'
from pathlib import Path
import sys
p = Path(sys.argv[1])
text = p.read_text()
start = text.index("      inline = [")
end = text.index("      ]", start) + len("      ]")
text = text[:start] + '''      inline = [
        "echo $$ > output/worker.pid",
        "sleep 600 &",
        "echo $! > output/child.pid",
        "echo VMCTL_DISCONNECT_READY >&2",
        "wait"
      ]''' + text[end:]
p.write_text(text)
PY

rm -f -- "$cancel_work/disconnect/output/worker.pid" "$cancel_work/disconnect/output/child.pid"
vm --state-dir "$cancel_state" image build --no-cache \
  -t cancellation/disconnect "$cancel_work/disconnect" \
  < /dev/null > "$cancel_work/disconnect.stdout" 2> "$cancel_work/disconnect.stderr" &
cancel_client_pid=$!
for attempt in $(seq 1 100); do
  if test -s "$cancel_work/disconnect/output/child.pid"; then break; fi
  sleep 0.1
done
test -s "$cancel_work/disconnect/output/child.pid"
cancel_worker_pid=$(cat "$cancel_work/disconnect/output/worker.pid")
cancel_child_pid=$(cat "$cancel_work/disconnect/output/child.pid")
kill -0 "$cancel_client_pid"
kill -0 "$cancel_worker_pid"
kill -0 "$cancel_child_pid"
kill -KILL "$cancel_client_pid"
if wait "$cancel_client_pid"; then
  printf 'FAIL: killed client exited successfully\n' >&2
else
  printf 'Expected killed-client exit %s\n' "$?"
fi

sleep 2
ps -o pid,ppid,stat,args -p "$cancel_worker_pid,$cancel_child_pid"
timeout 10s vm --state-dir "$cancel_state" image list
find "$cancel_state/failures/image-build" -maxdepth 1 -type f -name '*.log' -print
rg -n 'VMCTL_DISCONNECT_READY|canceled|killed|signal' "$cancel_state/failures/image-build"
```

Expect both recorded workers to terminate promptly; `ps` normally prints only
its header and exits nonzero once they are gone. A briefly visible `Z` is a
terminated process awaiting reaping, not running work. A live shell or sleep
remaining after the cancellation deadline is a failure. The daemon must
remain responsive, and the canceled tag must not be published. The failure
bundle remains discoverable even though its original client is gone.

Stdin was `/dev/null` throughout this case: ordinary stdin EOF must not cancel
the request before the client disconnects. Repeat the case with fresh PID
files to check that workers do not accumulate.

## Check failure retention

```sh
for attempt in $(seq 1 12); do
  if vm --state-dir "$cancel_state" image build \
    -t cancellation/preflight "$cancel_work/preflight" \
    > /dev/null 2> "$cancel_work/retention.stderr"; then
    printf 'FAIL: preflight fixture unexpectedly succeeded\n' >&2
    break
  fi
done
find "$cancel_state/failures/image-build" -maxdepth 1 -type f -name '*.log' | wc -l
stat -c '%a %n' "$cancel_state/failures/image-build"
find "$cancel_state/failures/image-build" -maxdepth 1 -type f -name '*.log' \
  -exec stat -c '%a %s %n' {} +
```

Expect ten retained bundle logs, a `0700` directory, and `0600` files. Each
bundle keeps at most 4 MiB of transcript plus bounded metadata and diagnostic
text; truncation retains the beginning and end with omitted-byte counts.
Oversized-output behavior and output-writer failures are also covered by the
subprocess regression tests. Capture a bundle needed for review before
running further failures that could rotate it out.

## Optional guest checks

The remaining checks create one test-owned guest from a checked-in Linux root
recipe. The fixture uses systemd and the library's `vm` SSH user; it does not
require a particular host distribution. Verify KVM first and select the recipe
matching the host architecture:

```sh
test -c /dev/kvm && test -r /dev/kvm && test -w /dev/kvm
case "$(uname -m)" in
  x86_64) cancel_guest_arch=amd64 ;;
  aarch64|arm64) cancel_guest_arch=arm64 ;;
  *) printf 'No guest fixture for this architecture\n' >&2; exit 1 ;;
esac
vm --state-dir "$cancel_state" image build -t cancellation/base \
  "$cancel_repo/library/roots/ubuntu-26.04-$cancel_guest_arch/build"
cat > "$cancel_work/probes.json" <<'JSON'
{
  "version": 1,
  "health": {"provider": "ssh", "user": "vm", "command": ["true"], "timeout": "10s"}
}
JSON
vm --state-dir "$cancel_state" create --name cancellation-node --image cancellation/base \
  --probes-file "$cancel_work/probes.json"
vm --state-dir "$cancel_state" start --accelerator kvm cancellation-node
vm --state-dir "$cancel_state" health --wait --timeout 5m cancellation-node
vm --state-dir "$cancel_state" shell cancellation-node -- true
```

The root image registers readiness only. The supported machine-level probe
override above adds the SSH health check used by this plan.

Optionally verify `vm cp` with a unique file copied to
the guest and back. Both transfers must succeed, and `cmp` must exit zero:

```sh
cancel_copy_name="${cancel_work##*/}-copy.txt"
printf 'vmctl copy acceptance: %s\n' "$cancel_copy_name" > "$cancel_work/$cancel_copy_name"
vm --state-dir "$cancel_state" cp "$cancel_work/$cancel_copy_name" \
  "cancellation-node:/tmp/$cancel_copy_name"
vm --state-dir "$cancel_state" cp "cancellation-node:/tmp/$cancel_copy_name" \
  "$cancel_work/copy-returned.txt"
cmp "$cancel_work/$cancel_copy_name" "$cancel_work/copy-returned.txt"
vm --state-dir "$cancel_state" shell cancellation-node -- rm -- "/tmp/$cancel_copy_name"
```

Disconnect log followers repeatedly, leaving the guest running:

```sh
find "/proc/$cancel_daemon_pid/fd" -maxdepth 1 -type l | wc -l
for attempt in $(seq 1 10); do
  vm --state-dir "$cancel_state" logs --follow cancellation-node \
    > "$cancel_work/follow.stdout" 2> "$cancel_work/follow.stderr" &
  cancel_follow_pid=$!
  sleep 0.2
  kill -KILL "$cancel_follow_pid"
  if wait "$cancel_follow_pid"; then
    printf 'FAIL: follower exited successfully after SIGKILL\n' >&2
  fi
done
sleep 2
find "/proc/$cancel_daemon_pid/fd" -maxdepth 1 -type l | wc -l
timeout 10s vm --state-dir "$cancel_state" ps
```

Expect responsive subsequent requests and no accumulating client sockets or
console descriptors. Descriptor counts can briefly vary with background
work; repeated growth warrants investigation. The busy-log regression test
checks cancellation even when the stream never reaches EOF.

Check cancellation of a local SSH session owned by the daemon:

```sh
vm --state-dir "$cancel_state" shell cancellation-node -- sh -c \
  'echo $$ > /tmp/vmctl-cancellation-shell.pid; exec sleep 600' \
  < /dev/null > "$cancel_work/shell.stdout" 2> "$cancel_work/shell.stderr" &
cancel_shell_pid=$!
sleep 2
ps -o pid,ppid,args --ppid "$cancel_daemon_pid"
kill -KILL "$cancel_shell_pid"
if wait "$cancel_shell_pid"; then
  printf 'FAIL: shell client exited successfully after SIGKILL\n' >&2
fi
sleep 2
ps -o pid,ppid,args --ppid "$cancel_daemon_pid"
vm --state-dir "$cancel_state" shell cancellation-node -- true
```

The local SSH command for this test must disappear, and a new shell must
work. Remote process lifetime also depends on guest SSH behavior. Clean up
the test's recorded guest process if it remains:

```sh
vm --state-dir "$cancel_state" shell cancellation-node -- sh -c \
  'if test -f /tmp/vmctl-cancellation-shell.pid; then
     kill "$(cat /tmp/vmctl-cancellation-shell.pid)" 2>/dev/null || true
     rm /tmp/vmctl-cancellation-shell.pid
   fi'
```

For a live force-preemption check, make normal systemd shutdown wait in a
test service's `ExecStop`. The unit exists only in the guest's `/run` and is
removed by its next boot:

```sh
cat > "$cancel_work/stop-delay.service" <<'UNIT'
[Unit]
Description=vmctl cancellation test shutdown delay
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/bin/true
ExecStop=/usr/bin/sleep 600
TimeoutStopSec=10min
UNIT
vm --state-dir "$cancel_state" shell cancellation-node -- sudo tee \
  /run/systemd/system/vmctl-cancellation-stop.service \
  < "$cancel_work/stop-delay.service" > /dev/null
vm --state-dir "$cancel_state" shell cancellation-node -- sudo systemctl daemon-reload
vm --state-dir "$cancel_state" shell cancellation-node -- sudo systemctl start vmctl-cancellation-stop.service
vm --state-dir "$cancel_state" shell cancellation-node -- systemctl show \
  vmctl-cancellation-stop.service -p ActiveState -p ExecStop -p TimeoutStopUSec

vm --state-dir "$cancel_state" restart cancellation-node \
  > "$cancel_work/restart.stdout" 2> "$cancel_work/restart.stderr" &
cancel_restart_pid=$!
sleep 3
kill -0 "$cancel_restart_pid"
timeout 30s vm --state-dir "$cancel_state" kill cancellation-node
if wait "$cancel_restart_pid"; then
  printf 'FAIL: preempted graceful restart reported success\n' >&2
else
  printf 'Expected interrupted-restart exit %s\n' "$?"
fi
cat "$cancel_work/restart.stderr"
vm --state-dir "$cancel_state" ps
sleep 3
vm --state-dir "$cancel_state" ps
```

The service must initially be active and the graceful restart must still be
pending when checked. Otherwise the fixture did not establish a graceful
wait and this run is inconclusive. Force-stop must complete within the
30-second test deadline, the original request must return, and later
reconciliation must leave the guest stopped.

To test forced restart, start the guest again and recreate the temporary
stop-delay unit:

```sh
vm --state-dir "$cancel_state" start --accelerator kvm cancellation-node
vm --state-dir "$cancel_state" health --wait --timeout 5m cancellation-node
vm --state-dir "$cancel_state" shell cancellation-node -- sudo tee \
  /run/systemd/system/vmctl-cancellation-stop.service \
  < "$cancel_work/stop-delay.service" > /dev/null
vm --state-dir "$cancel_state" shell cancellation-node -- sudo systemctl daemon-reload
vm --state-dir "$cancel_state" shell cancellation-node -- sudo systemctl start vmctl-cancellation-stop.service
cancel_original_boot=$(vm --state-dir "$cancel_state" shell cancellation-node -- cat /proc/sys/kernel/random/boot_id)
vm --state-dir "$cancel_state" restart cancellation-node \
  > "$cancel_work/force-restart.stdout" 2> "$cancel_work/force-restart.stderr" &
cancel_restart_pid=$!
sleep 3
kill -0 "$cancel_restart_pid"
timeout 30s vm --state-dir "$cancel_state" restart --force cancellation-node
if wait "$cancel_restart_pid"; then
  printf 'FAIL: preempted graceful restart reported success\n' >&2
else
  printf 'Expected interrupted-restart exit %s\n' "$?"
fi
vm --state-dir "$cancel_state" health --wait --timeout 5m cancellation-node
cancel_replacement_boot=$(vm --state-dir "$cancel_state" shell cancellation-node -- cat /proc/sys/kernel/random/boot_id)
test "$cancel_original_boot" != "$cancel_replacement_boot"
vm --state-dir "$cancel_state" ps
```

Expect the original request to return and exactly one replacement guest to
become healthy with a different boot ID. The focused lifecycle tests provide
deterministic coverage for both force outcomes and for client disconnect
during the same wait.

## Save results and clean up

If the optional guest was created, remove it first:

```sh
vm --state-dir "$cancel_state" rm --force cancellation-node
```

Save the failure bundles before removing the test state. Select only the
registration whose path matches the generated test directory:

```sh
cp -a "$cancel_state/failures" "$cancel_work/saved-failures"
vm state list
cancel_state_id=$(vm state list | awk -v expected="$cancel_state" '$NF == expected {print $1}')
test -n "$cancel_state_id"
vm state rm "$cancel_state_id"
cancel_results="${cancel_work}.tgz"
tar -C "$cancel_work" -czf "$cancel_results" .
rm -rf -- "$cancel_work"
printf 'Saved test results: %s\n' "$cancel_results"
```

Keep the result archive private until reviewed. Record the candidate commit,
test output, any live-test failure, and relevant daemon journal entries with
it. If a temporary host was provisioned for these checks, remove it through its
normal lifecycle after saving the results. Record which checks ran and their
outcomes; the guide itself is not evidence of a passing acceptance run.
