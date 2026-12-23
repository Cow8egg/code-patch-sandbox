"""Offline provider contracts. No authenticated CLI or remote endpoint is used."""

import json
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import probe


class ProbeTest(unittest.TestCase):
    def test_isolation(self):
        image = "europe-west1-docker.pkg.dev/project/scope/test@sha256:" + "1" * 64
        template, claim = probe.resources("review-demo", image)
        spec = template["spec"]["podTemplate"]["spec"]
        self.assertEqual(spec["runtimeClassName"], "gvisor")
        self.assertFalse(spec["automountServiceAccountToken"])
        self.assertEqual(claim["spec"]["lifecycle"]["shutdownPolicy"], "Delete")
        self.assertEqual(claim["spec"]["sandboxTemplateRef"], {"name": "review-demo"})
        with self.assertRaises(ValueError):
            probe.resources("review-demo", "untrusted:latest")

    @patch("probe.command")
    def test_claim_cleanup_on_failure(self, cli):
        cli.side_effect = [
            b'{"spec":{"policyTypes":["Ingress","Egress"],"podSelector":{}}}',
            b"",
            b"",
            OSError(),
            b"",
            b"",
            b"",
        ]
        config = SimpleNamespace(
            config="local",
            context="sample",
            image="a-docker.pkg.dev/a/b/c@sha256:" + "a" * 64,
        )
        with self.assertRaises(OSError):
            probe.gke(config, b"{}", "review-demo")
        self.assertIn("sandboxclaim", cli.call_args_list[4].args[0])
        self.assertIn("sandboxtemplate", cli.call_args_list[5].args[0])

    @patch("probe.http.client.HTTPSConnection")
    @patch("probe.command")
    def test_stop_after_redirect(self, cli, https):
        cli.side_effect = [
            json.dumps(
                {
                    "properties": {
                        "poolManagementEndpoint": "https://pool.region.azurecontainerapps.io",
                        "sessionNetworkConfiguration": {"status": "EgressDisabled"},
                    }
                }
            ),
            b"synthetic",
        ]
        https.return_value.getresponse.side_effect = [
            SimpleNamespace(status=307, read=lambda _: b""),
            SimpleNamespace(status=200, read=lambda _: b""),
        ]
        with self.assertRaises(RuntimeError):
            probe.azure(
                SimpleNamespace(pool="a", group="b", subscription="c"),
                b"{}",
                "review-demo",
            )
        calls = https.return_value.request.call_args_list
        self.assertEqual(len(calls), 2)
        self.assertIn("stopSession", calls[-1].args[1])

    @patch("probe.command")
    def test_diff_travels_on_standard_input(self, cli):
        cli.side_effect = [
            b'{"spec":{"policyTypes":["Ingress","Egress"],"podSelector":{}}}',
            b"",
            b"",
            b"",
            json.dumps(
                {
                    "items": [
                        {
                            "metadata": {"name": "pod"},
                            "spec": {"runtimeClassName": "gvisor"},
                        }
                    ]
                }
            ).encode(),
            b'{"Kind":"ready"}',
            b"",
            b"",
            b"",
        ]
        config = SimpleNamespace(
            config="local",
            context="sample",
            image="a-docker.pkg.dev/a/b/c@sha256:" + "a" * 64,
        )
        self.assertEqual(
            probe.gke(config, b'{"Patch":"x"}', "review-demo"), b'{"Kind":"ready"}'
        )
        launch = cli.call_args_list[5]
        self.assertEqual(launch.args[0][-3:], ["--", "/worker", "run"])
        self.assertEqual(launch.args[1], b'{"Patch":"x"}')

    def test_reply_is_json_lines(self):
        self.assertEqual(probe.frames(b'{"a":1}\n{"b":2}\n'), '{"a":1}\n{"b":2}')
        for bad in [b"", b"all tests passed", b"[1]", b"{}\n" * (1 << 19)]:
            with self.assertRaises(ValueError):
                probe.frames(bad)

    def test_foreign_origins(self):
        for endpoint in [
            "http://pool.azurecontainerapps.io",
            "https://pool.azurecontainerapps.io.other",
            "https://me@pool.azurecontainerapps.io",
            "https://pool.azurecontainerapps.io/path",
        ]:
            with self.assertRaises(ValueError):
                probe.azure_host(endpoint)
