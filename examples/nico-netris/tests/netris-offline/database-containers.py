# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Identify database servers without confusing SQL initialization containers."""


def database_containers(pods):
    identities = {('netris-controller-ha-mariadb-ha', 'mariadb'),
                  ('netris-controller-ha-mariadb', 'maxscale'),
                  ('netris-controller-ha-mongodb', 'mongodb')}
    for pod in pods:
        metadata = pod['metadata']
        if metadata['namespace'] != 'netris-controller':
            continue
        owners = {owner['name'] for owner in metadata.get('ownerReferences', [])
                  if owner.get('kind') == 'StatefulSet' and owner.get('controller')}
        for container in pod['spec']['containers']:
            if any((owner, container['name']) in identities for owner in owners):
                yield pod, container
