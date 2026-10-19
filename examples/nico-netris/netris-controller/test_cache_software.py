#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
from pathlib import Path
import unittest
import os
import tempfile
import tarfile
import json
import subprocess
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('cache_software', (Path(__file__).parent / 'build').joinpath('cache-software.py'))
cache = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cache)


class CacheTests(unittest.TestCase):
    @unittest.skipUnless(os.environ.get('NETRIS_CACHE_INTEGRATION') == '1', 'requires Skopeo and registry access')
    def test_vendor_mixed_media_image_keeps_digest_and_runtime_name(self):
        digest = 'sha256:53178bf173c247ebed00ba3217fdaed2a30bc55e55f435810b996877a4774432'
        reference = 'docker.io/netrisai/controller-grpc:4.6.0.007'
        with tempfile.TemporaryDirectory() as directory:
            target = Path(directory) / 'grpc.tar'
            cache.copy_container('docker.io/netrisai/controller-grpc@' + digest, reference, target)
            with tarfile.open(target) as archive:
                index = json.load(archive.extractfile('index.json'))
            self.assertEqual(index['manifests'][0]['digest'], digest)
            self.assertEqual(index['manifests'][0]['annotations']['org.opencontainers.image.ref.name'], reference)

    def test_truncated_transfer_is_retried_without_reusing_partial_archive(self):
        import io
        reference = 'registry.example/controller:1'
        calls = []
        with tempfile.TemporaryDirectory() as directory:
            target = Path(directory) / 'image.tar'
            def copy(args, **kwargs):
                calls.append(args)
                self.assertFalse(target.exists())
                if len(calls) == 1:
                    target.write_bytes(b'partial archive')
                    raise subprocess.CalledProcessError(1, args)
                data = json.dumps({'manifests': [{'annotations': {'org.opencontainers.image.ref.name': reference}}]}).encode()
                with tarfile.open(target, 'w') as archive:
                    member = tarfile.TarInfo('index.json')
                    member.size = len(data)
                    archive.addfile(member, io.BytesIO(data))
            with patch.object(cache.subprocess, 'run', side_effect=copy), patch.object(cache.time, 'sleep'):
                cache.copy_container('registry.example/controller@sha256:abc', reference, target)
            self.assertEqual(len(calls), 2)

    def test_permanent_transfer_failure_stops_and_removes_partial_archive(self):
        with tempfile.TemporaryDirectory() as directory:
            target = Path(directory) / 'image.tar'
            def fail(args, **kwargs):
                target.write_bytes(b'partial')
                raise subprocess.CalledProcessError(1, args)
            with patch.object(cache.subprocess, 'run', side_effect=fail) as run, patch.object(cache.time, 'sleep'):
                with self.assertRaises(subprocess.CalledProcessError):
                    cache.copy_container('registry.example/controller@sha256:abc', 'registry.example/controller:1', target)
            self.assertEqual(run.call_count, 3)
            self.assertFalse(target.exists())

    def test_publisher_download_keeps_mirror_runtime_name(self):
        requested = 'docker-registry1.mariadb.com/library/mariadb:10.11.16'
        source, runtime = cache.container_names(requested)
        self.assertEqual(source, 'docker.io/library/mariadb:10.11.16')
        self.assertEqual(runtime, requested)

    def test_unrelated_registry_is_not_rewritten(self):
        ref = 'docker-registry2.mariadb.com/mariadb/maxscale:23.08.5'
        self.assertEqual(cache.container_names(ref), (ref, ref))
        self.assertEqual(cache.container_names('busybox'), ('docker.io/library/busybox:latest',) * 2)

    def test_rejects_old_chart_for_requested_release(self):
        import io
        with tempfile.TemporaryDirectory() as directory:
            target = Path(directory) / 'chart.tgz'
            with tarfile.open(target, 'w:gz') as archive:
                data = b'name: netris-controller\nappVersion: 4.6.0.1\n'
                member = tarfile.TarInfo('netris-controller/Chart.yaml')
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
            with self.assertRaisesRegex(ValueError, 'expected 4.18.0, got 4.6.0.1'):
                cache.validate_chart(target, '4.18.0')

    def test_collects_operator_created_image_references(self):
        self.assertEqual(cache.image_refs({'data': {
            'RELATED_IMAGE_MAXSCALE': 'registry.example/maxscale:1',
            'RELATED_IMAGE_MARIADB_NAME': 'registry.example/mariadb',
            'PASSWORD': 'not-an-image'}}), {'registry.example/maxscale:1'})

    def test_collects_init_containers_hooks_and_nested_workloads(self):
        docs = [{'spec': {'template': {'spec': {
            'containers': [{'image': 'app:1'}],
            'initContainers': [{'image': 'init:2'}]}}}},
            {'kind': 'Job', 'metadata': {'annotations': {'helm.sh/hook': 'post-install'}},
             'spec': {'template': {'spec': {'containers': [{'image': 'hook:3'}]}}}}]
        self.assertEqual(cache.image_refs(docs), {'app:1', 'init:2', 'hook:3'})

    def test_fails_closed_when_vendor_step_changes(self):
        with self.assertRaisesRegex(ValueError, 'Pinned installer changed'):
            cache.replace_exact('curl changed-url', 'curl pinned-url', 'local-file')
        with self.assertRaises(ValueError):
            cache.replace_exact('download download', 'download', 'local-file')

    def test_explicit_duplicate_replacement(self):
        self.assertEqual(cache.replace_exact('download download', 'download', 'local', 2), 'local local')


if __name__ == '__main__':
    unittest.main()
