#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise the storage guards without a containerd daemon or root access."""
import contextlib
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch


def module(filename):
    path = Path(__file__).resolve().parents[2] / "build" / filename
    spec = importlib.util.spec_from_file_location(path.stem, path)
    result = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(result)
    return result


storage = module("configure-containerd-storage.py")
cleanup = module("cleanup-containerd-image.py")
V2 = '[plugins."io.containerd.grpc.v1.cri".containerd]'
V3 = "[plugins.'io.containerd.cri.v1.images']"


class StorageTest(unittest.TestCase):
    def test_versions_and_quotes(self):
        for version, table in [(2, V2), (3, V3)]:
            with self.subTest(version=version):
                source = f'version = {version}\n{table}\n    discard_unpacked_layers = false # cache\n'
                result = storage.render(source)
                self.assertEqual(result, source.replace('= false', '= true'))
                self.assertEqual(storage.render(result), result)

    def test_insert_preserves_template_and_other_tables(self):
        source = f'version = 2\n{V2}\n    snapshotter = "${{SNAPSHOTTER}}"\n[unrelated]\ndiscard_unpacked_layers = false\n'
        expected = source.replace(V2, V2 + '\n    discard_unpacked_layers = true')
        self.assertEqual(storage.render(source), expected)

    def test_insert_into_empty_table(self):
        source = f'version = 3\n{V3}'
        expected = source + '\n    discard_unpacked_layers = true\n'
        self.assertEqual(storage.render(source), expected)
        self.assertEqual(storage.render(expected), expected)

    def test_ambiguous_or_invalid_config_is_rejected(self):
        cases = [
            'version = 1\n' + V2,
            'version = 2\nversion = 3\n' + V2,
            'version = 2\n[plugins."io.containerd.grpc.v1.cri"]\n',
            f'version = 2\n{V2}\n{V2}\n',
            f'version = 2\n{V2}\ndiscard_unpacked_layers = false\ndiscard_unpacked_layers = true\n',
            f'version = 2\n{V2}\ndiscard_unpacked_layers = "false"\n',
        ]
        for source in cases:
            with self.subTest(source=source), self.assertRaises(ValueError):
                storage.render(source)

    def test_atomic_edit_retains_permissions_and_restart_intent(self):
        with tempfile.TemporaryDirectory() as directory:
            template = Path(directory) / 'template'
            pending = Path(directory) / 'state' / 'pending'
            template.write_text(f'version = 2\n{V2}\n')
            template.chmod(0o640)
            original = template.read_text()
            with patch.object(storage.os, 'replace', side_effect=OSError('fixture replacement failed')):
                with self.assertRaisesRegex(OSError, 'fixture replacement failed'):
                    storage.configure(template, pending)
            self.assertEqual(template.read_text(), original)
            self.assertTrue(pending.is_file())
            storage.configure(template, pending)
            self.assertEqual(template.stat().st_mode & 0o777, 0o640)
            self.assertEqual(pending.stat().st_mode & 0o777, 0o600)
            self.assertIn('discard_unpacked_layers = true', template.read_text())
            # A failed restart leaves the marker, even with an unchanged config.
            storage.configure(template, pending)
            self.assertTrue(pending.exists())
            pending.unlink()
            storage.configure(template, pending)
            self.assertFalse(pending.exists())

    def test_invalid_config_does_not_change_file_or_request_restart(self):
        with tempfile.TemporaryDirectory() as directory:
            template = Path(directory) / 'template'
            pending = Path(directory) / 'pending'
            template.write_text('version = 1\n')
            with self.assertRaises(ValueError):
                storage.configure(template, pending)
            self.assertEqual(template.read_text(), 'version = 1\n')
            self.assertFalse(pending.exists())

    def test_diagnostics(self):
        stderr = io.StringIO()
        with contextlib.redirect_stderr(stderr):
            self.assertEqual(storage.main([]), 2)
        self.assertEqual(stderr.getvalue(), 'NICo containerd storage configuration needs two paths\n  usage: vm-nico-configure-containerd-storage TEMPLATE RESTART_MARKER\n')
        stderr = io.StringIO()
        with patch.object(storage, 'configure', side_effect=ValueError('fixture invalid table')), contextlib.redirect_stderr(stderr):
            self.assertEqual(storage.main(['template', 'pending']), 1)
        self.assertEqual(stderr.getvalue(), 'NICo containerd storage configuration failed\n  expected template: template\n  system error: fixture invalid table\n')


class Containerd:
    """An indexed image, its content labels, and its committed rootfs snapshot."""
    reference = 'localhost:32000/nico/nvmetal-carbide:nico-local'

    def __init__(self, architecture='amd64'):
        self.calls = []
        self.mutations = []
        self.documents = {}
        self.architecture = architecture
        diffs = ['sha256:' + 'a' * 64, 'sha256:' + 'b' * 64]
        self.chain = 'sha256:' + hashlib.sha256(' '.join(diffs).encode()).hexdigest()
        self.config = self.add({'architecture': architecture, 'os': 'linux', 'rootfs': {'type': 'layers', 'diff_ids': diffs}})
        self.layers = ['sha256:' + 'c' * 64, 'sha256:' + 'd' * 64]
        self.manifest = self.add({'config': {'digest': self.config}, 'layers': [{'digest': value} for value in self.layers]})
        self.index = self.add({'manifests': [
            {'digest': self.manifest, 'platform': {'architecture': architecture, 'os': 'linux'}},
            {'digest': 'sha256:' + 'e' * 64, 'platform': {'architecture': 'unknown', 'os': 'unknown'}},
        ]})
        self.snapshot = {'Name': self.chain, 'Kind': 'Committed'}
        self.content_labels = {
            self.manifest: {cleanup.CONFIG_LABEL: self.config, 'fixture.keep': 'value'},
            self.config: {cleanup.SNAPSHOT_LABEL: self.chain},
            'another-manifest': {cleanup.LAYER_LABEL + '0': self.layers[0]},
        }
        self.content_labels[self.manifest].update({cleanup.LAYER_LABEL + str(i): value for i, value in enumerate(self.layers)})

    def add(self, document):
        raw = json.dumps(document).encode()
        digest = 'sha256:' + hashlib.sha256(raw).hexdigest()
        self.documents[digest] = raw
        return digest

    def run(self, *args):
        self.calls.append(args)
        if args == ('images', 'ls', 'name==' + self.reference):
            return f'REF TYPE DIGEST SIZE\n{self.reference} application/vnd.oci.image.index.v1+json {self.index} 1\n'.encode()
        if args[:2] == ('content', 'get'):
            return self.documents[args[2]]
        if args == ('snapshots', '--snapshotter', 'overlayfs', 'info', self.chain):
            return json.dumps(self.snapshot).encode()
        if args[:2] == ('content', 'label'):
            labels = self.content_labels[args[2]]
            if len(args) > 3:
                self.mutations.append(args)
                for argument in args[3:]:
                    key, value = argument.split('=', 1)
                    if value:
                        raise AssertionError('cleanup must only remove layer labels')
                    del labels[key]
            return ','.join(key + '=' + value for key, value in sorted(labels.items())).encode()
        if args[:2] == ('leases', 'create'):
            self.mutations.append(args)
            self.lease = args[3]
            if args != ('leases', 'create', '--id', self.lease, '--expires', '5m'):
                raise AssertionError(args)
            return (self.lease + '\n').encode()
        if args == ('leases', 'delete', '--sync', self.lease):
            self.mutations.append(args)
            return b''
        raise AssertionError(args)

    def discard(self):
        cleanup.Cleanup(self.run).discard(self.reference, self.architecture)


class CleanupTest(unittest.TestCase):
    def test_collects_only_compressed_references_and_retries_collection(self):
        for architecture in ('amd64', 'arm64'):
            with self.subTest(architecture=architecture):
                ctr = Containerd(architecture)
                ctr.discard()
                self.assertEqual(ctr.content_labels[ctr.manifest], {cleanup.CONFIG_LABEL: ctr.config, 'fixture.keep': 'value'})
                self.assertEqual(ctr.content_labels[ctr.config], {cleanup.SNAPSHOT_LABEL: ctr.chain})
                self.assertEqual(ctr.content_labels['another-manifest'], {cleanup.LAYER_LABEL + '0': ctr.layers[0]})
                self.assertEqual([call[:2] for call in ctr.mutations], [('content', 'label'), ('leases', 'create'), ('leases', 'delete')])
                ctr.mutations.clear()
                ctr.discard()
                self.assertEqual([call[:2] for call in ctr.mutations], [('leases', 'create'), ('leases', 'delete')])

    def test_direct_manifest_without_index(self):
        ctr = Containerd()
        ctr.index = ctr.manifest
        ctr.discard()

    def test_platform_and_snapshot_guards_precede_mutation(self):
        for fault in ('architecture', 'active', 'wrong-name', 'snapshot-reference', 'config-reference', 'layer-reference', 'layer-label-name', 'corrupt-content'):
            with self.subTest(fault=fault):
                ctr = Containerd()
                if fault == 'architecture':
                    ctr.architecture = 'arm64'
                elif fault == 'active':
                    ctr.snapshot['Kind'] = 'Active'
                elif fault == 'wrong-name':
                    ctr.snapshot['Name'] = 'other'
                elif fault == 'snapshot-reference':
                    ctr.content_labels[ctr.config].clear()
                elif fault == 'config-reference':
                    del ctr.content_labels[ctr.manifest][cleanup.CONFIG_LABEL]
                elif fault == 'layer-reference':
                    ctr.content_labels[ctr.manifest][cleanup.LAYER_LABEL + '0'] = ctr.config
                elif fault == 'layer-label-name':
                    ctr.content_labels[ctr.manifest][cleanup.LAYER_LABEL + 'other'] = ctr.layers[0]
                else:
                    ctr.documents[ctr.config] += b' '
                with self.assertRaises(ValueError):
                    ctr.discard()
                self.assertEqual(ctr.mutations, [])

    def test_missing_snapshot_fails_before_mutation(self):
        ctr = Containerd()
        def run(*args):
            if args[0] == 'snapshots':
                raise subprocess.CalledProcessError(1, ['ctr', *args])
            return ctr.run(*args)
        with self.assertRaises(subprocess.CalledProcessError):
            cleanup.Cleanup(run).discard(ctr.reference, ctr.architecture)
        self.assertEqual(ctr.mutations, [])

    def test_config_and_layer_counts_must_match(self):
        for fault in ('platform', 'count', 'digest'):
            with self.subTest(fault=fault):
                ctr = Containerd()
                config = json.loads(ctr.documents[ctr.config])
                if fault == 'platform':
                    config['os'] = 'windows'
                elif fault == 'count':
                    config['rootfs']['diff_ids'].pop()
                else:
                    config['rootfs']['diff_ids'][0] = 'invalid'
                ctr.config = ctr.add(config)
                ctr.index = ctr.add({'config': {'digest': ctr.config}, 'layers': [{'digest': value} for value in ctr.layers]})
                with self.assertRaises(ValueError):
                    ctr.discard()
                self.assertEqual(ctr.mutations, [])

    def test_failed_collection_is_returned_and_can_be_retried(self):
        ctr = Containerd()
        def run(*args):
            if args[:2] == ('leases', 'delete'):
                raise subprocess.CalledProcessError(1, ['ctr', *args])
            return ctr.run(*args)
        with self.assertRaises(subprocess.CalledProcessError):
            cleanup.Cleanup(run).discard(ctr.reference, ctr.architecture)
        ctr.mutations.clear()
        ctr.discard()
        self.assertEqual([call[:2] for call in ctr.mutations], [('leases', 'create'), ('leases', 'delete')])

    def test_cli_diagnostics(self):
        cases = [
            ([], 'NICo containerd cache cleanup needs an image and architecture\n  usage: vm-nico-cleanup-containerd-image IMAGE ARCHITECTURE\n'),
            (['image', 's390x'], 'NICo containerd cache cleanup has an unsupported architecture\n  architecture: s390x\n  expected architectures: amd64, arm64\n'),
            (['image,other', 'amd64'], 'NICo containerd cache cleanup has an invalid image reference\n'),
        ]
        for args, expected in cases:
            with self.subTest(args=args):
                stderr = io.StringIO()
                with contextlib.redirect_stderr(stderr):
                    self.assertEqual(cleanup.main(args), 2)
                self.assertEqual(stderr.getvalue(), expected)
        stderr = io.StringIO()
        with patch.object(cleanup.Cleanup, 'discard', side_effect=ValueError('fixture missing snapshot')), contextlib.redirect_stderr(stderr):
            self.assertEqual(cleanup.main(['image', 'amd64']), 1)
        self.assertEqual(stderr.getvalue(), 'NICo containerd cache cleanup failed\n  image: image\n  system error: fixture missing snapshot\n')


if __name__ == '__main__':
    unittest.main()
