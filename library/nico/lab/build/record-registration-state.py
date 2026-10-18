#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Read-only, bounded registration evidence for lab assembly failures."""

import json
import os
import re
import subprocess
import sys


SENSITIVE = r"authorization|(?:access|refresh|id)[_-]?token|token|(?:api|private)[_-]?key|password|passwd|client[_-]?secret|secret|credentials?"
COMPONENTS = {
    "nico-rest": r"nico-rest-(site-agent|workflow|api)(-|$)",
    "temporal": r"temporal-(frontend|history|matching|worker)(-|$)",
    "nico-system": r"nico-api(-|$)",
}


def redact_text(text):
    text = re.sub(r"-----BEGIN [A-Z0-9 ]+-----.*?-----END [A-Z0-9 ]+-----", "[REDACTED PEM]", text, flags=re.S)
    text = re.sub(r"\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b", "[REDACTED JWT]", text)
    text = re.sub(r"(://)[^\s/@]+@", r"\1[REDACTED]@", text)
    text = re.sub(r"\b(Bearer|Basic)\s+[^\s\"',;]+", r"\1 [REDACTED]", text, flags=re.I)
    return re.sub(
        rf"([\"']?\b(?:{SENSITIVE})[\"']?\s*[:=]\s*)(\"(?:\\.|[^\"\\])*\"|'(?:\\.|[^'\\])*'|[^\s,;}}&\"']+)",
        lambda match: match[1] + '"[REDACTED]"', text, flags=re.I,
    )


def redact(text):
    def clean(value):
        if isinstance(value, dict):
            return {key: "[REDACTED]" if re.fullmatch(SENSITIVE, key, re.I) else clean(item)
                    for key, item in value.items()}
        if isinstance(value, list):
            return [clean(item) for item in value]
        if isinstance(value, str):
            return redact_text(value)
        return value

    # Remove complete multi-line PEM blocks before splitting unstructured logs.
    text = re.sub(r"-----BEGIN [A-Z0-9 ]+-----.*?-----END [A-Z0-9 ]+-----", "[REDACTED PEM]", text, flags=re.S)
    lines = []
    for line in text.splitlines():
        try:
            line = json.dumps(clean(json.loads(line)), separators=(",", ":"))
        except json.JSONDecodeError:
            line = redact_text(line)
        lines.append(line)
    return "\n".join(lines)


def report_site(site):
    snapshot = {key: site.get(key) for key in ("id", "name", "status")}
    snapshot["statusHistory"] = [
        {key: event.get(key) for key in ("status", "message", "created", "updated")}
        for event in (site.get("statusHistory") or [])[:10]
    ]
    print("NICo registration snapshot: REST site and recent status history")
    print(redact(json.dumps(snapshot)))


def probe(arguments):
    try:
        result = subprocess.run(arguments, capture_output=True, text=True, errors="replace", timeout=15, check=False)
    except subprocess.TimeoutExpired:
        print("warning: registration probe exceeded 15 seconds; continuing snapshot")
        return "", False
    except OSError as error:
        print(f"warning: could not start registration probe: {redact(str(error))}; continuing snapshot")
        return "", False
    if result.returncode:
        print(f"warning: registration probe exited {result.returncode}; continuing snapshot")
    if result.stderr:
        print(redact(result.stderr))
    return result.stdout, result.returncode == 0


def container_snapshot(container):
    snapshot = {"name": container["name"], "ready": container.get("ready"),
                "restarts": container.get("restartCount")}
    for field in ("state", "lastState"):
        snapshot[field] = {
            state: {key: detail[key] for key in ("reason", "exitCode") if key in detail}
            for state, detail in container.get(field, {}).items()
        }
    return snapshot


def collect():
    kubectl = [os.environ.get("KUBECTL_BIN", "/snap/microk8s/current/kubectl"), "--request-timeout=10s"]
    print("NICo registration snapshot: component pod readiness and restarts", flush=True)
    inventory, complete = probe(kubectl + ["get", "pods", "--all-namespaces", "-o", "json"])
    if not complete:
        return 1
    try:
        pods = [pod for pod in json.loads(inventory)["items"]
                if re.match(COMPONENTS.get(pod["metadata"]["namespace"], r"(?!)"), pod["metadata"]["name"])]
        # Site-agent evidence comes first, even if later probes exhaust the outer deadline.
        pods.sort(key=lambda pod: ("site-agent" not in pod["metadata"]["name"], pod["metadata"]["namespace"], pod["metadata"]["name"]))
        if not pods:
            print("warning: no registration component pods found")
            return 1
        for pod in pods:
            namespace, name = pod["metadata"]["namespace"], pod["metadata"]["name"]
            status = pod.get("status", {})
            containers = {item["name"]: item for item in status.get("containerStatuses", [])}
            # Never emit the Pod spec, annotations, environment, ConfigMaps or Secrets.
            print(redact(json.dumps({"namespace": namespace, "pod": name, "phase": status.get("phase"),
                "conditions": [{key: item.get(key) for key in ("type", "status", "reason", "message")}
                               for item in status.get("conditions", [])],
                "containers": [container_snapshot(item) for item in containers.values()]})))
            for container in pod["spec"]["containers"]:
                container_name = container["name"]
                previous = containers.get(container_name, {}).get("restartCount", 0) > 0
                for suffix in ([], ["--previous"]) if previous else ([],):
                    print(f"NICo registration snapshot: {namespace}/{name}/{container_name} {'previous' if suffix else 'current'} logs", flush=True)
                    # No --since cutoff: a one-shot pairing error may predate the
                    # lengthy boot-media build. Bound log volume instead.
                    output, succeeded = probe(kubectl + ["logs", "-n", namespace, f"pod/{name}", "-c", container_name,
                        "--tail=100", "--limit-bytes=32768"] + suffix)
                    complete = succeeded and complete
                    print(redact(output))
    except (ValueError, KeyError, TypeError) as error:
        print(f"warning: invalid registration diagnostic response ({type(error).__name__}); snapshot incomplete")
        return 1
    return 0 if complete else 1


def main():
    if sys.argv[1:] == ["--site"]:
        try:
            report_site(json.load(sys.stdin))
        except (ValueError, KeyError, TypeError, AttributeError):
            print("warning: invalid REST site snapshot", file=sys.stderr)
            return 1
        return 0
    if sys.argv[1:]:
        print("usage: nico-local-record-registration-state [--site]", file=sys.stderr)
        return 2
    return collect()


if __name__ == "__main__":
    sys.exit(main())
