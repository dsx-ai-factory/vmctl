<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Reproduce image-build failure diagnostics

Use this guide to verify nested Packer output, useful preflight diagnostics, and
bounded failure bundles. Run it on a dedicated Linux test host with the candidate
`vm` installed in `PATH` and its matching user daemon running. These file-source
fixtures require no guest or KVM and fail before disk finalization or publication.

## Prerequisites and candidate verification

Prepare the host using the [installation instructions](../README.md#development),
[host requirements](host-setup.md), and [user daemon setup](runtime-daemon.md).
The reproductions require Bash, ripgrep, standard Linux command-line tools, and
the image-build dependencies checked by `vm doctor`. Source-level regression
tests also require the repository's Go toolchain.

Run as a normal user so commands exercise the daemon request path. Start a Bash
shell in the checkout under test and use that same shell for all sections; later
commands reuse variables created earlier. Stop on unexpected failures. Expected
nonzero exits are described next to their commands.

```sh
failure_repo=$(pwd -P)
test -f "$failure_repo/go.mod"
vm doctor

command -v vm
systemctl --user show vm-daemon.service -p MainPID -p ExecStart
failure_daemon_pid=$(systemctl --user show vm-daemon.service -p MainPID --value)
test "$failure_daemon_pid" -gt 0
sha256sum "$(command -v vm)" "/proc/$failure_daemon_pid/exe"
```

The two checksums must match. Resolve a failed doctor check or client/daemon
mismatch before continuing. All commands use a dedicated test state directory.
For a baseline comparison, run the failure cases against the previous version
in a separate test environment and save its client output and daemon journal.

## Run the regression tests

```sh
cd "$failure_repo"
go test -race ./internal/app ./internal/build ./internal/clients/packer \
  ./internal/commandlog ./internal/image ./internal/subprocess
```

The tests cover output routing for concurrent build requests, inspection and
build errors, final diagnostic records without a newline, wrapped error causes,
default preflight bundles, private file permissions, redaction of known build
variables, bounded transcripts, retention, and bundle-write failures.

## Reproduce a nested Packer failure

The recipe uses the same built-in file source and shell-local post-processor
pattern as the integration fixtures. Its local command deliberately exits 42.

```sh
umask 077
failure_work=$(mktemp -d "$HOME/vmctl-image-diagnostics.XXXXXX")
failure_state="$failure_work/state"
unset VM_SUBCOMMAND_DEBUG_DIR
mkdir -p "$failure_work/fail/output" "$failure_work/preflight" "$failure_work/saved-failures"

cat > "$failure_work/fail/Image.pkr.hcl" <<'HCL'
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
  content = "diagnostic test seed\n"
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

if vm --state-dir "$failure_state" image build --no-cache \
  -t diagnostics/failure "$failure_work/fail" \
  > "$failure_work/build.stdout" 2> "$failure_work/build.stderr"; then
  printf 'FAIL: the fixture unexpectedly succeeded\n' >&2
else
  printf 'Expected build failure, exit %s\n' "$?"
fi
cat "$failure_work/build.stdout" "$failure_work/build.stderr"
rg 'VMCTL_EXPECTED_BUILD_FAILURE' "$failure_work/build.stdout" "$failure_work/build.stderr"
rg 'phase:|failing command:|failure bundle:' "$failure_work/build.stderr"
failure_bundle=$(sed -n 's/^  failure bundle: //p' "$failure_work/build.stderr")
test -f "$failure_bundle"
rg 'VMCTL_EXPECTED_BUILD_FAILURE|packer build' "$failure_bundle"
stat -c '%a %s %n' "$failure_bundle"
cp -a "$failure_bundle" "$failure_work/saved-failures/"
```

Expect the nested error text in the client output, followed by one terminal
structured diagnostic identifying the build phase, failing Packer command,
and an existing failure-bundle path. The bundle must contain the command and
nested output with the debug environment variable unset. Its file mode must be
`0600`. The recipe's exit 42 need not equal the CLI's exit status: Packer and
the CLI have their own exit-code contracts.

## Reproduce a preflight failure

The empty recipe directory has no `Image.pkr.hcl`, so this case fails before
starting Packer:

```sh
if vm --state-dir "$failure_state" image build \
  -t diagnostics/preflight "$failure_work/preflight" \
  > "$failure_work/preflight.stdout" 2> "$failure_work/preflight.stderr"; then
  printf 'FAIL: missing Image.pkr.hcl unexpectedly succeeded\n' >&2
else
  printf 'Expected preflight failure, exit %s\n' "$?"
fi
cat "$failure_work/preflight.stderr"
rg 'Image.pkr.hcl|phase:|failure bundle:' "$failure_work/preflight.stderr"
failure_preflight_bundle=$(sed -n 's/^  failure bundle: //p' "$failure_work/preflight.stderr")
test -f "$failure_preflight_bundle"
rg 'Image.pkr.hcl' "$failure_preflight_bundle"
cp -a "$failure_preflight_bundle" "$failure_work/saved-failures/"
vm --state-dir "$failure_state" image list
```

Expect a missing-entrypoint diagnostic and a readable failure bundle describing
that failure. Neither failed tag should be published. Invalid command-line
syntax rejected before application dispatch is outside the image-build bundle
boundary.

## Check bounded retention

The earlier bundles have been copied outside the rotating directory. Generate
enough additional failures to exercise its retention limit:

```sh
for attempt in $(seq 1 12); do
  if vm --state-dir "$failure_state" image build \
    -t diagnostics/preflight "$failure_work/preflight" \
    > /dev/null 2> "$failure_work/retention.stderr"; then
    printf 'FAIL: preflight fixture unexpectedly succeeded\n' >&2
    break
  fi
done
find "$failure_state/failures/image-build" -maxdepth 1 -type f -name '*.log' | wc -l
stat -c '%a %n' "$failure_state/failures/image-build"
find "$failure_state/failures/image-build" -maxdepth 1 -type f -name '*.log' \
  -exec stat -c '%a %s %n' {} +
```

Expect ten retained logs, a `0700` directory, and `0600` files. Each bundle keeps
at most 4 MiB of transcript and 64 KiB of diagnostic text, plus bounded metadata.
Oversized records preserve their beginning and end with omitted-byte counts;
the bundle tests cover those limits. See [failure bundle contents and
redaction](subcommand-debug-logs.md) before sharing any saved output.

## Save results and clean up

Save the retained logs and remove only the state registration whose path
matches the generated test directory:

```sh
cp -a "$failure_state/failures/image-build" "$failure_work/saved-failures/retained"
journalctl --user -u vm-daemon.service --no-pager > "$failure_work/daemon.journal"
vm state list
failure_state_id=$(vm state list | awk -v expected="$failure_state" '$NF == expected {print $1}')
test -n "$failure_state_id"
vm state rm "$failure_state_id"
failure_results="${failure_work}.tgz"
tar -C "$failure_work" -czf "$failure_results" .
rm -rf -- "$failure_work"
printf 'Saved test results: %s\n' "$failure_results"
```

Keep the archive private until reviewed. Record the candidate commit, automated
test output, and observed results with it. If a temporary host was provisioned,
remove it through its normal lifecycle after saving the results. The guide
itself is not evidence of a passing acceptance run.
