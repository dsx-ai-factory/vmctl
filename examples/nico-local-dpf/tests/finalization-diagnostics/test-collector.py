#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import contextlib
import importlib.util
import io
import json
import subprocess
import sys
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("collector", sys.argv.pop(1))
collector = importlib.util.module_from_spec(spec)
spec.loader.exec_module(collector)


def pod(namespace, name, restarts=0):
    return {
        "metadata": {"namespace": namespace, "name": name, "annotations": {"token": "annotation-secret"}},
        "spec": {"containers": [{"name": "server", "env": [{"value": "environment-secret"}]}]},
        "status": {"phase": "Running", "containerStatuses": [{
            "name": "server", "ready": True, "restartCount": restarts,
            "state": {"running": {}},
            "lastState": {"terminated": {"reason": "OOMKilled", "exitCode": 137}},
        }]},
    }


class Diagnostics(unittest.TestCase):
    def test_collects_all_registration_components_and_previous_logs(self):
        pods = [pod("nico-rest", f"nico-rest-site-agent-{i}", i) for i in range(3)]
        pods += [pod("nico-rest", "nico-rest-workflow-cloud-worker-abc"),
                 pod("nico-rest", "nico-rest-api-abc"), pod("temporal", "temporal-frontend-abc"),
                 pod("nico-system", "nico-api-abc"), pod("other", "nico-api-unrelated")]
        calls = []

        def run(args, **kwargs):
            calls.append(args)
            self.assertLessEqual(kwargs["timeout"], 15)
            if "get" in args:
                return subprocess.CompletedProcess(args, 0, json.dumps({"items": pods}), "")
            self.assertIn("--tail=100", args)
            self.assertFalse(any(arg.startswith("--since") for arg in args))
            self.assertIn("--limit-bytes=32768", args)
            if "pod/nico-rest-site-agent-0" in args:
                raise subprocess.TimeoutExpired(args, 15)
            if "pod/nico-rest-site-agent-1" in args and "--previous" not in args:
                return subprocess.CompletedProcess(args, 9, "", "token=credential-secret")
            return subprocess.CompletedProcess(args, 0, '{"level":"error","message":"registration failed","token":"credential-secret"}\n', "")

        output = io.StringIO()
        with patch.object(collector.subprocess, "run", side_effect=run), contextlib.redirect_stdout(output):
            self.assertEqual(collector.collect(), 1)
        text = output.getvalue()
        for name in ("nico-rest-site-agent-2", "nico-rest-workflow-cloud-worker-abc", "nico-rest-api-abc", "temporal-frontend-abc", "nico-api-abc"):
            self.assertIn(name, text)
        self.assertIn("registration failed", text)
        self.assertIn("OOMKilled", text)
        self.assertIn("warning:", text)
        self.assertEqual(sum("--previous" in call for call in calls), 2)
        for forbidden in ("credential-secret", "environment-secret", "annotation-secret", "nico-api-unrelated"):
            self.assertNotIn(forbidden, text)

    def test_unavailable_or_invalid_inventory_is_reported(self):
        for failure in (OSError("missing kubectl"), subprocess.CompletedProcess([], 0, "not-json", "")):
            kwargs = {"side_effect": failure} if isinstance(failure, Exception) else {"return_value": failure}
            output = io.StringIO()
            with patch.object(collector.subprocess, "run", **kwargs), contextlib.redirect_stdout(output):
                self.assertEqual(collector.collect(), 1)
            self.assertIn("warning:", output.getvalue())

    def test_complete_snapshot_succeeds(self):
        inventory = {"items": [pod("nico-rest", "nico-rest-site-agent-0")]}
        responses = [subprocess.CompletedProcess([], 0, json.dumps(inventory), ""),
                     subprocess.CompletedProcess([], 0, "registration failed at initial startup", "")]
        output = io.StringIO()
        with patch.object(collector.subprocess, "run", side_effect=responses), contextlib.redirect_stdout(output):
            self.assertEqual(collector.collect(), 0)
        self.assertIn("registration failed at initial startup", output.getvalue())

    def test_redacts_credentials_but_retains_error_context(self):
        text = '\n'.join([
            '{"message":"pairing failed","client_secret":"json-secret","nested":{"access_token":"nested-secret"}}',
            'Authorization: Bearer bearer-secret password="quoted secret" token=inline-secret',
            'connect https://user:url-secret@example.test/path?api_key=query-secret',
            'jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.signature',
            '-----BEGIN PRIVATE KEY-----', 'private-material', '-----END PRIVATE KEY-----',
        ])
        result = collector.redact(text)
        self.assertIn("pairing failed", result)
        for secret in ("json-secret", "nested-secret", "bearer-secret", "quoted secret", "inline-secret", "url-secret", "query-secret", "eyJhbG", "private-material"):
            self.assertNotIn(secret, result)

    def test_site_snapshot_is_allowlisted(self):
        snapshot = {"id": "site-id", "name": "lab", "status": "Pending",
                    "token": "top-secret", "statusHistory": [{"status": "Pending", "message": "pairing failed token=history-secret", "created": "now", "credentials": "nested-secret"}]}
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            collector.report_site(snapshot)
        text = output.getvalue()
        self.assertIn("Pending", text)
        self.assertIn("pairing failed", text)
        for secret in ("top-secret", "history-secret", "nested-secret"):
            self.assertNotIn(secret, text)
        self.assertEqual(json.loads(text.splitlines()[1])["statusHistory"][0]["message"], 'pairing failed token="[REDACTED]"')

    def test_json_messages_remain_valid_and_redact_escaped_values(self):
        message = 'pairing failed password="a quoted secret" token=inline-secret'
        output = collector.redact(json.dumps({"message": message, "nested": {"client_secret": "secret"}}))
        decoded = json.loads(output)
        self.assertEqual(decoded["message"], 'pairing failed password="[REDACTED]" token="[REDACTED]"')
        self.assertEqual(decoded["nested"]["client_secret"], "[REDACTED]")


if __name__ == "__main__":
    unittest.main()
