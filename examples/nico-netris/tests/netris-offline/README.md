<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Disconnected controller initialization

Build `netris-controller` as `nico-netris/netris-controller-4.18-candidate` using the
pinned installer input described in the image specification. The build downloads
K3s, its airgap image bundle, the Netris, cert-manager, and MariaDB operator charts, their rendered
container dependencies (including operator-created workloads), and the Arista
4.18.0.003 agent RPM. It does not boot K3s or
create a controller database, administrator password, or enrollment token.

Start this test with the installed `vm` matching the host daemon:

```sh
vm stack -f examples/nico-netris/tests/netris-offline/vm.yaml validate
vm stack -f examples/nico-netris/tests/netris-offline/vm.yaml up
vm shell nico-netris-offline-controller -- sudo bash -s \
  < examples/nico-netris/tests/netris-offline/controller-network.sh
```

There is one isolated network and `allow_egress: false`. Configure the guest's
address through vsock. The unreachable gateway supplies the default route K3s
requires and a nonempty CoreDNS forwarder setting without providing Internet
access. Run preparation after the guest SSH/vsock service has started. First boot must initialize K3s,
load locally cached images, install local charts, and generate fresh credentials.

For the TCG qualification, copy `emulation-probes.py` from `tests/netris-bootstrap`
and `wait-controller.sh` from `tests/arista-enrollment` into the guest's root-only
`/var/lib/netris-enrollment` directory. Run the latter through a durable job.
For the 4.18 chart, it waits for bootstrap completion and checks every pod.
The Graphite health-check adjustment applies only to older images.

Acceptance requires the image readiness command to pass, authenticated local API
access, and no missing container image dependencies. Check the software manifest
at `/usr/local/libexec/netris/cache/software-manifest.json`. The administrator
password must exist only in runtime state. This test does not establish switch
control or remove any Netris licensing requirement.

Always remove the disposable VM and its network after the test:

```sh
vm stack -f examples/nico-netris/tests/netris-offline/vm.yaml down --force
```

`prepare.py` stages these test helpers through `vm shell` and runs the network
setup in one operation:

```sh
python3 examples/nico-netris/tests/netris-offline/prepare.py
```

Cache regression tests run separately from VM qualification. The integration
case needs Skopeo, Python with PyYAML, and access to the public image registry:

```sh
NETRIS_CACHE_INTEGRATION=1 python3 examples/nico-netris/netris-controller/test_cache_software.py
```

It checks the vendor gRPC image that cannot be converted to a Docker archive by
Ubuntu 22.04's Skopeo. The cache preserves its OCI manifest and records the image
name K3s must find at runtime.

After the readiness monitor passes, run the acceptance checks inside the guest:

```sh
vm shell nico-netris-offline-controller -- sudo python3 /var/lib/netris-enrollment/acceptance.py
```

The previous **4.6** qualification on 2026-10-13 passed: all 20 cached application images were present, all
26 pods were ready or completed, and authenticated API access succeeded.

The 4.18 candidate has not yet passed guest qualification. Its vendor-selected
chart is `netris-controller-ha-0.15.0-alpha.5` (chart metadata appVersion
`4.18.0-alpha.2`). The pinned installer maps controller 4.18 to this chart;
its older non-HA chart path still selects a 4.6 chart. The lab uses one replica
per service and database, with MariaDB Operator and cert-manager installed
before the controller. This is a single-node lab configuration, not HA.
Acceptance also verifies the running backend image reports the 4.18.0 release.

The first corrected 4.18 build on 2026-10-15 reached 29 completed image archives,
then failed while copying a cert-manager controller layer from Quay with
`unexpected EOF`. No candidate image or test VM was produced. The cache now
retries a failed copy up to three times, removes partial archives before retry,
and preserves the final error if all attempts fail. Regression tests cover both
recovery from a partial copy and permanent failure. The subsequent build succeeded on spark5 as
`nico-netris/netris-controller-4.18-candidate`, image
`sha256:d2a6eff8ace8fb1d4c4e548d2c6e93799482ff6f5384b8839edca6be53bb1dfb`
(5.3 GiB). The first disconnected run was stopped after reproducing the
bootstrap gaps described below; its disposable VM and network were removed.

The first guest run exposed a bootstrap gap: the Netris chart creates TCP
IngressRoutes for agent services, but the default K3s Traefik configuration
only exposed web ports. The regression check reproduced missing TCP ports
2003, 3033, 3034, 4222, and 50051, then verified all five appeared after applying
`netris-controller/build/traefik.yaml`. This HelmChartConfig retains K3s's bundled
chart and cached image. The bootstrap recipe now applies it automatically,
and acceptance checks both API and agent service ports. The first disposable
VM received this correction in place; its original image required rebuilding before
promotion and tested again from a fresh boot.


The same disposable run exposed a one-member NATS cluster waiting indefinitely
for JetStream routing. The lab now explicitly disables NATS clustering instead
of only reducing its replica count. Applying the rendered configuration to the
disposable guest made NATS ready with both containers running. This is suitable
only for the single-node lab profile.

Database startup remained blocked by container creation deadlines under x86 TCG
emulation. MongoDB reported a deadline while extracting an already cached image
layer; MariaDB also reported `CreateContainerError`. The guest had ample free
memory but sustained CPU contention. The next candidate increases kubelet's
runtime request timeout to ten minutes and disables background APT timers.
Acceptance verifies the effective kubelet setting. These changes still require
a fresh cold-start qualification; an in-place diagnostic recovery is not an
image acceptance result. Database acceptance also requires every MariaDB SqlJob
to report `Complete=True` with reason `JobComplete`, since a completed failed
job must not count as successful initialization.

The corrected image rebuilt successfully on spark5 in 26 minutes 15 seconds:
`sha256:dce938488979271bbc41eebac5744b13fcdcb7bbe76c92390fb9eb5a3dd0476f`.
A fresh disconnected qualification ran against this image. The original
diagnostic guest and its network were removed before starting the new run.


The corrected image **did not pass qualification**. Its fresh guest verified
`runtimeRequestTimeout=10m0s`, disabled APT timers, healthy cert-manager and
MariaDB operator pods, and Traefik with seven service-load-balancer containers.
Netris chart creation then failed because the MariaDB admission webhook
`vmariadb-v1alpha1.kb.io` exceeded its ten-second request timeout while validating
the MariaDB resource. This was an admission request failure before database
initialization, not a failed SQL initialization job or an exhausted 35-minute
Helm readiness wait. Consequently the longer database container-creation timeout
has not yet been validated against successful database startup.

The runner retained the private bootstrap log on spark5 and removed the second
disposable VM and network. Stop at this qualification gate: the existing licensed
4.6 controller remains deployed, and the 4.18 image must not be promoted on the
strength of its successful build alone. The next useful comparison is the same
cold-start test with native x86/KVM capacity, or a vendor-supported approach to
running this chart under the current emulation constraints. Further timeout
changes require evidence that they resolve the admission failure without merely
hiding an unstable controller. Neither switch-agent upgrade nor 4.18 fabric/VNI
interoperability has been qualified by these tests.


Following that failure, bootstrap now increases only the MariaDB validation
webhook timeout from the default 10 seconds to Kubernetes' maximum of 30 seconds,
after operator installation and before controller installation. The pinned
operator chart has no Helm value for this setting, so a strategic merge patch
selects `vmariadb-v1alpha1.kb.io` by name and preserves its fail-closed policy,
CA bundle, and validation rules. Acceptance checks both the effective timeout
and failure policy. This source change is not present in image `dce938488979`;
it still requires rebuilding and a fresh qualification. Helm's 35-minute
readiness wait remains unchanged because it was not the timeout that failed.


The 30-second MariaDB webhook timeout change was rebuilt on spark5 on
2026-10-15. Build `vm-netris-418-build-v5` completed successfully in 24 minutes
26 seconds, producing `nico-netris/netris-controller-4.18-candidate` at
`sha256:6aac9c2d8759b9e86341c9a0ed9d9597c4693504943d55c043210bd7f6878032`.
All 35 container archives were cached. This image supersedes the previous
candidate build; its cold-start qualification remains pending.

The v5 cold-start run during VPC/NFS preparation verified the MariaDB webhook
changed to `timeoutSeconds: 30` while retaining `failurePolicy: Fail`. MariaDB
admission succeeded and created its resource/StatefulSet, passing the previous
failure point. Standalone NATS also reached 2/2 Ready without an in-place patch.
Database and full API acceptance remain pending; these intermediate results do
not yet qualify the image for deployment.

The v5 run subsequently failed database startup: Kubernetes restarted MariaDB
after its default three-attempt startup probe failed, and MongoDB also restarted.
MariaDB later reported authentication failures; this does not establish whether
interrupted initialization or another credential problem was responsible. The
run was stopped without promoting the image.

The next candidate gives MariaDB, MaxScale, and MongoDB at least ten minutes
for startup under emulation, with ten-second probe timeouts. A Helm post-renderer
sets the operator resources using their supported partial probe overrides; it
requires the exact pinned resources and preserves their generated health checks.
Readiness and liveness remain enabled. Unit tests and a render of the pinned
chart pass; successful cold-start qualification is still required.

Build `vm-netris-418-build-v6` completed on spark5 in 26 minutes 21 seconds,
producing candidate image
`sha256:f9c5831ca1a2574972afcf4a7d4bbc5a4cf9ebd61f04175d0a8f567046a1ba97`.
It contains the database startup probe changes and all 35 cached archives.
Fresh disconnected qualification started after the build; this is not yet a
deployment-qualified result.

The v6 qualification failed before database creation: the new post-renderer
emitted YAML `null` documents for empty chart documents, and Helm installation
rejected them with `invalid Yaml document separator: null`. Local template
rendering had not caught Helm's stricter installation parsing. The renderer
now omits empty documents; a regression test fails with the old behavior and
passes with the fix. The runner retained private diagnostics and removed the
disposable VM and network.

A corrective layer is being built on spark5 through `vm image build --from`
using the exact v6 hash as parent. Its public recipe is retained under
`netris-418-inputs/renderer-fix-image` on spark5. It updates only the renderer,
blocks controller bootstrap during build, and refuses completion if runtime
credentials or Kubernetes server state exist. The main source recipe also
contains the corrected renderer for subsequent full builds.

The corrective layer completed in 2 minutes 37 seconds as
`sha256:039095b50f244c82c2d1d4b8904ac0579c1c24105fee9ffd895cd2ba847809b6`.
`vm image layers` verifies its parent is the exact v6 hash above. The build
passed both no-runtime-state guards. Fresh disconnected qualification is in
progress; no promotion or switch-agent upgrade has occurred.

## Fresh spark4 rebuild, 2026-10-15

The source baseline `47a041716d78b789e4e39f6824a3ce5ddf7e3c87` was rebuilt
on spark4 without importing built images from spark5. The initial 4.18 controller
image is `sha256:bb11847ccdb5954deee02fd509b82bbec78e5d851d279fd748682403025ff30c`.
Its disconnected cold start passed MariaDB admission, initialized the database,
and started the API dependencies, but **has not passed acceptance**.

MongoDB's `small` resource preset capped it at 750m CPU; its cgroup reported
throttling in 3,868 of 4,129 periods. Kubernetes events showed the ten-second
liveness command timing out and causing clean server shutdowns, rather than an
OOM kill. An in-place experiment raised the CPU limit to two cores, retained
the 768 MiB memory limit, and gave graceful shutdown five minutes. The StatefulSet was patched with 30-second probe timeouts and intervals, but
subsequent inspection found the replacement pod still using the original CPU
limit and ten-second probes. Its readiness failures therefore do not test the
proposed settings. The source contains these experimental settings; effective
pod settings and fresh-image acceptance still require verification.

The backend had no startup probe and was repeatedly restarted before becoming
ready. Adding a ten-minute startup allowance and ten-second HTTP probe timeouts
made the replacement backend Ready with zero restarts during the first ten
minutes. The post-renderer preserves `/health/` checks and any larger existing
budgets. Regression tests reproduce the missing startup allowance, and the
pinned vendor chart renders the corrected resources successfully:

```sh
vm shell nico-netris-offline-controller -- sudo python3 - \
  < examples/nico-netris/tests/netris-offline/check-emulation-profile.py
```

The HA monitor also reports plugin timeouts and exits with `time is changed`.
Its pod has no Kubernetes probes, so this is a separate application-level exit.
Guest and host wall clocks appeared aligned in a preliminary check; the cause
is not established. Its vendor-selected component image is
`controller-telescope-client:4.11.0-003`, as specified by the pinned 4.18 chart.
Do not replace component versions merely to make every image tag read 4.18.

These are diagnostics in a disposable 16 GiB guest, including live patches.
They neither qualify the original image nor establish the root stack's 12 GiB
controller sizing. A corrected image must pass a fresh cold start before
promotion. Spark5's working deployment was left intact.

The effective-pod investigation found Helm had overwritten the initial MongoDB
patches at 19:46 UTC. Reapplying the complete patch and checking both the
StatefulSet template and replacement pod verified CPU `2` and 30-second probes.
MongoDB then stayed Ready with zero restarts for twelve minutes, and the backend
for twenty-eight minutes, during the observation window ending 20:13 UTC.

The HA monitor's packaged checks launch expensive CLI processes with deadlines
as short as four seconds. A one-minute clock sample measured less than 0.2 ms
wall-clock/monotonic divergence and at most 86 ms scheduling delay; it did not
reproduce an actual clock jump. A lab ConfigMap retains all fifteen vendor
commands while staggering their schedules across two-minute intervals and
allowing sixty seconds per check. The replacement monitor remained Ready with
zero restarts for the first six minutes; this supports the scheduling experiment
but does not establish the internal watchdog's cause. The renderer mounts only
`/app/plugins-ha.conf` read-only and preserves the separate credential mount.
Tests compare every retained check against the pinned image's original config.

A separate bootstrap deadlock appeared after the application pods became ready:
Helm waited for the MongoDB backup PVC, while `local-path` waited for a first
consumer and its backup CronJob was not due yet. A one-shot Job mounted that
claim read-only on the backup's selected node and successfully bound it, allowing
bootstrap to finish. The renderer now includes that volume-initialization Job;
it leaves the backup schedule and existing contents intact. This follows
[Helm's PVC readiness check](https://github.com/helm/helm/blob/v3.17.3/pkg/kube/ready.go)
and the storage class's delayed binding contract. No persistent disks are
created outside Kubernetes provisioning.

Acceptance initially misidentified completed SQL initialization containers named
`mariadb` as database servers. It now selects the exact controller-owned database
StatefulSets; regression tests include completed SQL jobs and unrelated workloads.
The actual MariaDB and MaxScale containers retained the intended ten-minute
startup budgets and their vendor health checks.

The patched diagnostic guest passed acceptance at approximately 20:21 UTC:
34 distinct cached image references, all 51 pods Ready or Completed, all 17 SQL
initialization jobs successful, required API/agent ports reachable, and an
authenticated API request returning HTTP 200. This is **live recovery evidence**,
not acceptance of the original `bb11847ccdb5` image. The diagnostic VM and network
were removed, and a fresh corrected image rebuild started on spark4.

The next cold-start run uses the root deployment's 12 GiB and eight vCPUs.
After acceptance, require a five-minute stable observation window:

```sh
vm shell nico-netris-offline-controller -- sudo python3 /var/lib/netris-enrollment/stability.py
```

The observer fails if a running pod becomes unready, is replaced, or restarts;
completed initialization Jobs are excluded. `prepare.py` stages this observer
and the database ownership selector. Run their focused regression tests with:

```sh
python3 -m unittest discover -s examples/nico-netris/tests/netris-offline -p 'test_*.py'
```

The corrected full rebuild on spark4 completed in 19 minutes 29 seconds as
`sha256:77ee0d97b521f53f3d34c249fc837f97d501d46cc7fbd8518a911e016fc983e9`,
tagged `nico-netris/netris-controller-4.18-candidate`. All 35 container archives
were cached, and the build retained no cluster or runtime administrator state.
Fresh disconnected qualification started against that exact hash with 12 GiB
and eight vCPUs. It remains a candidate until that run and its stability window
pass; the root deployment's controller tag has not yet been promoted.

At approximately 21:19 UTC the corrected image passed fresh offline acceptance
at the root stack's 12 GiB/eight-vCPU sizing: all 51 pods Ready or Completed,
all 17 SQL initialization jobs successful, effective database/backend probe
settings and monitor configuration verified, and authenticated API HTTP 200.
No live application patches were applied to this guest. MongoDB, MariaDB,
MaxScale, and the backend had zero restarts during startup. KMS and monitoring
had initial startup restarts, so acceptance is followed by the separate stable
observation window before promotion. This records cold-start acceptance only;
the complete fabric and tenant NFS test still require the actual deployment.

The corrected guest subsequently passed all six stability samples (five minutes)
with 31 running pods continuously ready and no replacements or new restarts.
Final readiness and disposable VM/network cleanup also succeeded. The exact
`77ee0d97b521` image was promoted to `nico-netris/netris-controller-cached` on
spark4 at approximately 21:25 UTC. The full-stack launch checks image hashes
against a build manifest and supplies `NETRIS_LICENSE_KEY` at runtime; no
license was used in the image build or disposable offline qualification.
