#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import pathlib
import sys


def replace_once(contents: str, old: str, new: str, description: str) -> str:
    count = contents.count(old)
    if count != 1:
        raise ValueError(
            f"upstream NICo files contain {count} {description} blocks; expected exactly one"
        )
    return contents.replace(old, new)


def main() -> None:
    if len(sys.argv) != 3:
        raise ValueError("usage: prepare-keycloak.py DEPLOYMENT SETUP_SCRIPT")

    deployment_path = pathlib.Path(sys.argv[1])
    deployment = deployment_path.read_text(encoding="utf-8")
    pull_secret = (
        "      imagePullSecrets:\n"
        "        - name: image-pull-secret\n"
        "      containers:\n"
    )
    pull_secret_count = deployment.count(pull_secret)
    if pull_secret_count > 1:
        raise ValueError(
            "upstream NICo files contain multiple Keycloak image pull secret blocks"
        )
    if pull_secret_count == 1:
        deployment = deployment.replace(pull_secret, "      containers:\n")
    deployment = replace_once(
        deployment,
        "          image: quay.io/keycloak/keycloak:24.0",
        "          image: localhost:32000/nico/keycloak:24.0",
        "Keycloak image",
    )
    deployment_path.write_text(deployment, encoding="utf-8")

    setup_path = pathlib.Path(sys.argv[2])
    setup = setup_path.read_text(encoding="utf-8")
    setup = replace_once(
        setup,
        'kubectl rollout status deployment/keycloak -n "${NS}" --timeout=180s',
        'if ! kubectl rollout status deployment/keycloak -n "${NS}" --timeout=10m; then\n'
        '    echo "ERROR: Keycloak did not become ready" >&2\n'
        '    kubectl get pods -n "${NS}" -l app=keycloak -o wide >&2 || \\\n'
        '        echo "warning: failed to list Keycloak pods" >&2\n'
        '    kubectl describe pods -n "${NS}" -l app=keycloak >&2 || \\\n'
        '        echo "warning: failed to describe Keycloak pods" >&2\n'
        '    kubectl logs -n "${NS}" deployment/keycloak --all-containers --tail=200 >&2 || \\\n'
        '        echo "warning: failed to read Keycloak logs" >&2\n'
        '    exit 1\n'
        'fi',
        "Keycloak rollout command",
    )
    setup_path.write_text(setup, encoding="utf-8")


if __name__ == "__main__":
    main()
