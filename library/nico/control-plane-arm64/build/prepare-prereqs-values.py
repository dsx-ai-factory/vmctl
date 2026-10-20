# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import pathlib
import re
import sys


def replace_once(contents: str, old: str, new: str, description: str) -> str:
    count = contents.count(old)
    if count != 1:
        raise ValueError(
            f"upstream NICo values contain {count} {description} blocks; expected exactly one"
        )
    return contents.replace(old, new)


def configure_nico_rest_values(contents: str) -> str:
    # Keep explicit lab endpoints in Kubernetes' lower static NodePort band.
    # Upstream LoadBalancer/controller allocations retain their native behavior.
    # Upstream may document this setting inside the block. Keep its comments
    # intact and still require the known enabled endpoint exactly once.
    contents, count = re.subn(
        r"(?m)^(  nodePort:\n(?:    #[^\n]*\n)*"
        r"    enabled: true\n    port: )30388\n",
        r"\g<1>30083\n",
        contents,
    )
    if count != 1:
        raise ValueError(
            f"upstream NICo values contain {count} NICo REST NodePort setting "
            "blocks; expected exactly one"
        )
    return replace_once(
        contents,
        "  config:\n"
        "    keycloak:\n",
        "  config:\n"
        "    # FMDS serves metadata and NICo's phone-home endpoint on port 80.\n"
        "    # Pin the supported REST setting so older releases do not inject\n"
        "    # their legacy :7777 default into instance cloud-init data.\n"
        "    site:\n"
        "      phoneHomeUrl: \"http://169.254.169.254/latest/meta-data/phone_home\"\n"
        "    keycloak:\n",
        "NICo REST phone-home configuration",
    )


def configure_temporal_values(contents: str) -> str:
    return replace_once(
        contents,
        "  service:\n    type: NodePort\n    port: 8080\n    nodePort: 30233\n",
        "  service:\n    type: NodePort\n    port: 8080\n    nodePort: 30080\n",
        "Temporal UI NodePort setting",
    )


def configure_rest_postgres(contents: str) -> str:
    """Configure the standalone REST database before setup.sh applies Kustomize."""
    contents = replace_once(
        contents,
        '            limits:\n              memory: "512Mi"\n              cpu: "500m"',
        '            limits:\n              memory: "1Gi"\n              cpu: "2"',
        "standalone PostgreSQL resource limits",
    )
    contents = replace_once(
        contents,
        '          readinessProbe:\n',
        '          startupProbe:\n'
        '            exec:\n'
        '              command: [pg_isready, -U, postgres]\n'
        '            periodSeconds: 5\n'
        '            timeoutSeconds: 10\n'
        '            failureThreshold: 60\n'
        '          readinessProbe:\n'
        '            timeoutSeconds: 10\n',
        "standalone PostgreSQL readiness probe",
    )
    return replace_once(
        contents,
        '          livenessProbe:\n',
        '          livenessProbe:\n            timeoutSeconds: 10\n',
        "standalone PostgreSQL liveness probe",
    )


def main() -> None:
    if len(sys.argv) != 9:
        raise ValueError(
            "usage: prepare-prereqs-values.py VAULT_VALUES PREREQUISITE_VALUES "
            "UNSEAL_SCRIPT PREFLIGHT_SCRIPT POSTGRES_OPERATOR_VALUES "
            "NICO_REST_VALUES TEMPORAL_VALUES REST_POSTGRES_MANIFEST"
        )

    vault_path = pathlib.Path(sys.argv[1])
    vault_values = vault_path.read_text(encoding="utf-8")
    vault_values = replace_once(
        vault_values,
        '  resources:\n'
        '    requests:\n'
        '      cpu: 2000m\n'
        '      memory: 8Gi\n'
        '    limits:\n'
        '      cpu: 2000m\n'
        '      memory: 16Gi',
        '  resources:\n'
        '    requests:\n'
        '      cpu: 250m\n'
        '      memory: 256Mi\n'
        '    limits:\n'
        '      cpu: "1"\n'
        '      memory: 1Gi',
        "Vault resource settings",
    )
    vault_values = replace_once(
        vault_values,
        '    replicas: 3',
        '    replicas: 1',
        "Vault replica setting",
    )
    vault_values = replace_once(
        vault_values,
        '            min_quorum                    = 3',
        '            min_quorum                    = 1',
        "Vault minimum quorum setting",
    )
    vault_path.write_text(vault_values, encoding="utf-8")

    prereqs_path = pathlib.Path(sys.argv[2])
    prereqs_values = prereqs_path.read_text(encoding="utf-8")
    prereqs_values = replace_once(
        prereqs_values,
        'siteName: ""',
        'siteName: "nico-local-dns-lab"',
        "site name setting",
    )
    prereqs_values = replace_once(
        prereqs_values,
        '  instances: 3',
        '  instances: 1',
        "PostgreSQL instance setting",
    )
    prereqs_values = replace_once(
        prereqs_values,
        '  synchronousMode: true',
        '  synchronousMode: false',
        "PostgreSQL synchronous mode setting",
    )
    prereqs_values = replace_once(
        prereqs_values,
        '  resources:\n'
        '    limits:\n'
        '      cpu: "8"\n'
        '      memory: "16Gi"\n'
        '    requests:\n'
        '      cpu: "2"\n'
        '      memory: "4Gi"',
        '  resources:\n'
        '    limits:\n'
        '      cpu: "2"\n'
        '      memory: "2Gi"\n'
        '    requests:\n'
        '      cpu: "250m"\n'
        '      memory: "512Mi"',
        "PostgreSQL resource settings",
    )
    prereqs_path.write_text(prereqs_values, encoding="utf-8")

    unseal_path = pathlib.Path(sys.argv[3])
    unseal_script = unseal_path.read_text(encoding="utf-8")
    unseal_script = replace_once(
        unseal_script,
        'echo "Waiting for all 3 Vault pods to be initialized..."',
        'echo "Waiting for the single Vault pod to be initialized..."',
        "Vault initialization message",
    )
    unseal_script = replace_once(
        unseal_script,
        'for POD in vault-0 vault-1 vault-2; do',
        'for POD in vault-0; do',
        "Vault initialization loop",
    )
    unseal_script = replace_once(
        unseal_script,
        'echo "All Vault pods are initialized"',
        'echo "The Vault pod is initialized"',
        "Vault initialized message",
    )
    unseal_script = replace_once(
        unseal_script,
        'unseal_pod vault-0\n'
        '# Wait for vault-0 (leader) to be elected before unsealing followers\n'
        'sleep 10\n'
        'unseal_pod vault-1\n'
        'unseal_pod vault-2',
        'unseal_pod vault-0',
        "Vault unseal sequence",
    )
    unseal_script = replace_once(
        unseal_script,
        '    kubectl exec -n "${NAMESPACE}" vault-0 -c vault -- \\\n'
        '        vault operator init -tls-skip-verify -key-shares=5 -key-threshold=3 -format=json \\\n'
        '        > /tmp/cluster-keys.json',
        '    VAULT_POD_IP=""\n'
        '    for ATTEMPT in $(seq 1 "${VAULT_POD_IP_ATTEMPTS:-36}"); do\n'
        "        VAULT_POD_IP=\"$(kubectl get pod vault-0 -n \"${NAMESPACE}\" "
        "-o jsonpath='{.status.podIP}')\"\n"
        '        if [[ -n "${VAULT_POD_IP}" ]]; then\n'
        '            break\n'
        '        fi\n'
        '        echo "vault-0 has no pod IP (${ATTEMPT}/${VAULT_POD_IP_ATTEMPTS:-36}); retrying in ${VAULT_POD_IP_RETRY_DELAY_SECONDS:-5}s..." >&2\n'
        '        sleep "${VAULT_POD_IP_RETRY_DELAY_SECONDS:-5}"\n'
        '    done\n'
        '    if [[ -z "${VAULT_POD_IP}" ]]; then\n'
        '        echo "ERROR: vault-0 has no pod IP after ${VAULT_POD_IP_ATTEMPTS:-36} attempts" >&2\n'
        '        exit 1\n'
        '    fi\n'
        '    VAULT_INIT_RESPONSE=/tmp/vault-init-response.json\n'
        '    curl --fail --silent --show-error --insecure \\\n'
        '        --request POST \\\n'
        "        --header 'Content-Type: application/json' \\\n"
        "        --data '{\"secret_shares\":5,\"secret_threshold\":3}' \\\n"
        '        --output "${VAULT_INIT_RESPONSE}" \\\n'
        '        "https://${VAULT_POD_IP}:8200/v1/sys/init"\n'
        "    if ! jq -e '{unseal_keys_b64: .keys_base64, root_token: .root_token}\n"
        "        | select((.unseal_keys_b64 | type) == \"array\"\n"
        "          and (.unseal_keys_b64 | length) == 5\n"
        "          and (.root_token | type) == \"string\"\n"
        "          and (.root_token | length) > 0)' \\\n"
        '        "${VAULT_INIT_RESPONSE}" > /tmp/cluster-keys.json; then\n'
        '        rm -f "${VAULT_INIT_RESPONSE}" /tmp/cluster-keys.json\n'
        '        echo "ERROR: Vault initialization returned an invalid response" >&2\n'
        '        exit 1\n'
        '    fi\n'
        '    rm -f "${VAULT_INIT_RESPONSE}"',
        "Vault initialization command",
    )
    unseal_path.write_text(unseal_script, encoding="utf-8")

    preflight_path = pathlib.Path(sys.argv[4])
    preflight_script = preflight_path.read_text(encoding="utf-8")
    preflight_script = replace_once(
        preflight_script,
        '    if [[ "${_schedulable}" -lt 3 ]]; then\n'
        '        ERRORS+=("Only ${_schedulable}/${_total} nodes are schedulable '
        '(Ready + untainted) — at least 3 required for HA Vault and Postgres")\n'
        '    fi',
        '    if [[ "${_schedulable}" -lt 1 ]]; then\n'
        '        ERRORS+=("Only ${_schedulable}/${_total} nodes are schedulable '
        '(Ready + untainted) — at least 1 required for the NICo-local '
        'single-instance deployment")\n'
        '    fi',
        "schedulable node minimum",
    )
    preflight_path.write_text(preflight_script, encoding="utf-8")

    postgres_operator_path = pathlib.Path(sys.argv[5])
    postgres_operator_values = postgres_operator_path.read_text(encoding="utf-8")
    postgres_operator_image = (
        "image:\n"
        "  registry: ghcr.io\n"
        "  repository: zalando/postgres-operator\n"
        "  tag: v1.11.0\n"
    )
    if postgres_operator_image not in postgres_operator_values:
        if any(
            line == "image:" for line in postgres_operator_values.splitlines()
        ):
            raise ValueError(
                "upstream NICo postgres-operator values already override the image"
            )
        postgres_operator_values = (
            postgres_operator_values.rstrip()
            + "\n\n"
            + postgres_operator_image
        )
        postgres_operator_path.write_text(
            postgres_operator_values, encoding="utf-8"
        )

    nico_rest_path = pathlib.Path(sys.argv[6])
    nico_rest_values = nico_rest_path.read_text(encoding="utf-8")
    nico_rest_values = configure_nico_rest_values(nico_rest_values)
    nico_rest_path.write_text(nico_rest_values, encoding="utf-8")

    temporal_path = pathlib.Path(sys.argv[7])
    temporal_values = configure_temporal_values(temporal_path.read_text(encoding="utf-8"))
    temporal_path.write_text(temporal_values, encoding="utf-8")

    postgres_path = pathlib.Path(sys.argv[8])
    postgres_manifest = configure_rest_postgres(postgres_path.read_text(encoding="utf-8"))
    postgres_path.write_text(postgres_manifest, encoding="utf-8")


if __name__ == "__main__":
    main()
