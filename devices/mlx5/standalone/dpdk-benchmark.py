#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Guest-only benchmark for the isolated mlx5-perf fixture (setup.sh required)."""
import json
import os
import pathlib
import signal
import subprocess
import sys
import time


def run(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def cpu(pid):
    fields = pathlib.Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()
    return (int(fields[11]) + int(fields[12])) / os.sysconf("SC_CLK_TCK")


def main():
    mode, destination = sys.argv[1:]
    if mode not in ("interrupt", "poll"):
        raise ValueError("mode must be interrupt or poll")
    root = pathlib.Path(destination)
    root.mkdir(parents=True, exist_ok=False)
    ns = ["ip", "netns", "exec", "mlx5-perf"]
    backend = int(subprocess.check_output([
        "systemctl", "show", "mlx5-perf-backend.service", "-p", "MainPID", "--value"
    ]))
    command = ["/root/mlx5-perf/dpdk-forward", "-l", "0", "-n", "1",
               "--no-huge", "-m", "256", "--no-telemetry", "--file-prefix=mlx5-irq",
               "-a", "0000:01:00.0", "--", mode]
    with (root / "forwarder.log").open("w") as log:
        proc = subprocess.Popen(command, stdout=log, stderr=subprocess.STDOUT)
        try:
            for _ in range(100):
                if proc.poll() is not None:
                    raise RuntimeError(f"forwarder exited: {proc.returncode}")
                if "READY " in (root / "forwarder.log").read_text():
                    break
                time.sleep(0.1)
            else:
                raise TimeoutError("forwarder startup")
            run("ip", "link", "set", "dpdkirq0", "netns", "mlx5-perf")
            run(*ns, "ip", "link", "set", "dpdkirq0", "mtu", "1500", "up")
            run(*ns, "ip", "address", "add", "198.18.55.2/30", "dev", "dpdkirq0")
            run(*ns, "ip", "route", "add", "default", "via", "198.18.55.1")
            run(*ns, "ethtool", "-K", "dpdkirq0", "tx", "off", "tso", "off", "gso", "off", "gro", "off")
            pids = {"forwarder": proc.pid, "backend": backend}

            def measure(label, action):
                before = {name: cpu(pid) for name, pid in pids.items()}
                start = time.monotonic()
                action()
                elapsed = time.monotonic() - start
                values = {name: (cpu(pid) - before[name]) / elapsed * 100
                          for name, pid in pids.items()}
                (root / f"{label}-cpu.json").write_text(json.dumps(values))
                print(mode, label, values, flush=True)

            # Repeated isolated packets require the receive interrupt to rearm.
            with (root / "ping.txt").open("w") as output:
                run(*ns, "ping", "-c", "10", "-i", "0.5", "-W", "2", "198.18.55.1",
                    stdout=output, timeout=20)
            measure("idle", lambda: time.sleep(5))
            for direction, extra in (("forward", []), ("reverse", ["-R"])):
                with (root / f"{direction}.json").open("w") as output:
                    measure(direction, lambda: run(
                        *ns, "iperf3", "-c", "10.0.2.2", "-p", "15201", "-t", "10",
                        "-O", "2", "-J", *extra, stdout=output, timeout=30))
                result = json.loads((root / f"{direction}.json").read_text())
                print(mode, direction, result["end"]["sum_received"]["bits_per_second"] / 1e6,
                      "Mbps", flush=True)
            measure("idle-after", lambda: time.sleep(5))
            if os.environ.get("MLX5_OVERLOAD") == "1":
                with (root / "udp-overload.json").open("w") as output:
                    measure("udp-overload", lambda: run(
                        *ns, "iperf3", "-c", "10.0.2.2", "-p", "15201", "-u", "-b", "2G",
                        "-l", "1400", "-t", "5", "-J", stdout=output, timeout=20))
                # Overload must not strand either direction or the shutdown path.
                run(*ns, "ping", "-c", "3", "-W", "2", "198.18.55.1", timeout=10)
        finally:
            if proc.poll() is None:
                proc.send_signal(signal.SIGTERM)
                try:
                    proc.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()
                    raise RuntimeError("forwarder did not wake for shutdown")
            if proc.returncode:
                raise RuntimeError(f"forwarder failed: {proc.returncode}; see {root / 'forwarder.log'}")


if __name__ == "__main__":
    main()
