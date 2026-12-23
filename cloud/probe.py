"""Opt-in replay on a dedicated GKE namespace or Azure session pool."""

import argparse
import datetime
import http.client
import json
import re
import secrets
import signal
import subprocess
import sys
import urllib.parse

MAX_REQUEST = 64 << 10
MAX_REPLY = 1 << 20


def command(args, data=None, timeout=60):
    """Run a bounded CLI call without forwarding sensitive diagnostics."""
    return subprocess.run(
        args, check=True, input=data, capture_output=True, timeout=timeout
    ).stdout.strip()


def resources(name, image):
    """Create one gVisor template and expiring claim for an isolated stage."""
    if not re.fullmatch(
        r"[a-z0-9-]+-docker\.pkg\.dev/[a-z0-9_./-]+@sha256:[a-f0-9]{64}", image
    ):
        raise ValueError("use a pinned Artifact Registry digest")
    expires = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(
        minutes=8
    )
    api = "extensions.agents.x-k8s.io/v1beta1"
    metadata = {"name": name, "namespace": "review"}
    limits = {"cpu": "500m", "memory": "64Mi", "ephemeral-storage": "64Mi"}
    container = {
        "name": "worker",
        "image": image,
        "args": ["serve"],
        "resources": {"requests": limits, "limits": limits},
        "volumeMounts": [{"name": "checkout", "mountPath": "/work"}],
        "securityContext": {
            "allowPrivilegeEscalation": False,
            "readOnlyRootFilesystem": True,
            "capabilities": {"drop": ["ALL"]},
        },
    }
    spec = {
        "runtimeClassName": "gvisor",
        "automountServiceAccountToken": False,
        "enableServiceLinks": False,
        "restartPolicy": "OnFailure",
        "securityContext": {
            "runAsNonRoot": True,
            "runAsUser": 65532,
            "runAsGroup": 65532,
            "fsGroup": 65532,
            "seccompProfile": {"type": "RuntimeDefault"},
        },
        "nodeSelector": {"sandbox.gke.io/runtime": "gvisor"},
        "tolerations": [
            {"key": "sandbox.gke.io/runtime", "value": "gvisor", "effect": "NoSchedule"}
        ],
        "containers": [container],
        "volumes": [
            {"name": "checkout", "emptyDir": {"medium": "Memory", "sizeLimit": "4Mi"}}
        ],
    }
    template = {"metadata": {"labels": {"checkout": name}}, "spec": spec}
    return [
        {
            "apiVersion": api,
            "kind": "SandboxTemplate",
            "metadata": metadata,
            "spec": {"podTemplate": template},
        },
        {
            "apiVersion": api,
            "kind": "SandboxClaim",
            "metadata": metadata,
            "spec": {
                "sandboxTemplateRef": {"name": name},
                "lifecycle": {
                    "shutdownPolicy": "Delete",
                    "shutdownTime": expires.strftime("%Y-%m-%dT%H:%M:%SZ"),
                },
            },
        },
    ]


def gke(args, data, name):
    """Launch a cold claim and require foreground cleanup before returning."""
    kube = [
        "kubectl",
        "--kubeconfig",
        args.config,
        "--context",
        args.context,
        "--namespace",
        "review",
    ]
    policy = json.loads(
        command(kube + ["get", "networkpolicy", "deny-all", "-o", "json"])
    )["spec"]
    if (
        policy["podSelector"]
        or policy.get("egress")
        or policy.get("ingress")
        or set(policy["policyTypes"]) != {"Ingress", "Egress"}
    ):
        raise ValueError("missing isolation")
    created = []
    try:
        for resource in resources(name, args.image):
            command(kube + ["create", "-f", "-"], json.dumps(resource).encode())
            created.append(resource["kind"].lower())
        command(
            kube
            + [
                "wait",
                "sandboxclaim/" + name,
                "--for=condition=Ready",
                "--timeout=240s",
            ],
            timeout=250,
        )
        pods = json.loads(
            command(kube + ["get", "pods", "-l", "checkout=" + name, "-o", "json"])
        )
        (pod,) = pods["items"]
        if pod["spec"]["runtimeClassName"] != "gvisor":
            raise ValueError("wrong runtime")
        # The diff travels on standard input, so it never appears in a process list.
        return command(
            kube
            + [
                "exec",
                "-i",
                pod["metadata"]["name"],
                "-c",
                "worker",
                "--",
                "/worker",
                "run",
            ],
            data,
        )
    finally:
        failed = False
        for kind in reversed(created):
            try:
                command(
                    kube
                    + ["delete", kind, name, "--cascade=foreground", "--timeout=45s"]
                )
            except (OSError, subprocess.SubprocessError):
                failed = True
        remaining = command(
            kube + ["get", "pods", "-l", "checkout=" + name, "-o", "name"]
        )
        if failed or remaining:
            raise RuntimeError("cleanup not verified")


def frames(output):
    """Accept only JSON lines. The controller checks their token and order."""
    lines = output.decode().splitlines()
    if not lines or len(output) > MAX_REPLY:
        raise ValueError("missing reply")
    for line in lines:
        if not isinstance(json.loads(line), dict):
            raise ValueError("invalid reply")
    return "\n".join(lines)


def azure_host(endpoint):
    """Accept an Azure platform origin obtained directly from the control plane."""
    if not re.fullmatch(r"https://(?:[a-z0-9-]+\.)+azurecontainerapps\.io/?", endpoint):
        raise ValueError("invalid origin")
    return urllib.parse.urlsplit(endpoint).hostname


def azure(args, data, name):
    """Use one new session identifier per stage and explicitly stop it."""
    pool = json.loads(
        command(
            [
                "az",
                "containerapp",
                "sessionpool",
                "show",
                "--name",
                args.pool,
                "--resource-group",
                args.group,
                "--subscription",
                args.subscription,
                "-o",
                "json",
            ]
        )
    )["properties"]
    host = azure_host(pool["poolManagementEndpoint"])
    if pool["sessionNetworkConfiguration"]["status"].lower() != "egressdisabled":
        raise ValueError("pool must disable egress")
    token = command(
        [
            "az",
            "account",
            "get-access-token",
            "--subscription",
            args.subscription,
            "--resource",
            "https://dynamicsessions.io",
            "--query",
            "accessToken",
            "-o",
            "tsv",
        ]
    ).decode()

    def post(path, body):
        connection = http.client.HTTPSConnection(host, timeout=30)
        try:
            headers = {
                "Authorization": "Bearer " + token,
                "Content-Type": "application/json",
            }
            connection.request(
                "POST",
                path + "?api-version=2025-02-02-preview&identifier=" + name,
                body,
                headers,
            )
            response = connection.getresponse()
            result = response.read(MAX_REPLY + 1)
            if response.status != 200 or len(result) > MAX_REPLY:
                raise RuntimeError("session request failed")
            return result
        finally:
            connection.close()

    try:
        return post("/observe", data)
    finally:
        post("/.management/stopSession", b"")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--accept-charges", action="store_true", required=True)
    modes = parser.add_subparsers(dest="provider", required=True)
    for mode, keys in [
        ("gke", ["context", "config", "image"]),
        ("azure", ["subscription", "group", "pool"]),
    ]:
        sub = modes.add_parser(mode)
        for key in keys:
            sub.add_argument("--" + key, required=True)
    args = parser.parse_args()
    name = "review-" + secrets.token_hex(10)
    print("Probe", name, flush=True)
    data = sys.stdin.buffer.read(MAX_REQUEST + 1)
    if len(data) > MAX_REQUEST:
        raise ValueError()
    output = (gke if args.provider == "gke" else azure)(args, data, name)
    print(frames(output))


if __name__ == "__main__":

    def interrupt(*_):
        raise KeyboardInterrupt()

    signal.signal(signal.SIGTERM, interrupt)
    try:
        main()
    except (Exception, KeyboardInterrupt):
        sys.exit(
            "Provider probe failed. Check resources by probe name and verify cleanup."
        )
