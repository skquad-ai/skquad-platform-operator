#!/usr/bin/env python3
"""Prove that agents work on an installed platform.

Creates a squad and an agent through the API, sends the agent a message and
waits for its answer. The model is a stand-in that runs in the cluster, so no
provider key is needed. Expects a token-mode install in the skquad namespace.

Usage: test/agent/run.py isolated|open

  isolated  the agent must start behind the netpol-guard init container
  open      the agent must start without it
"""

import json
import pathlib
import subprocess
import sys
import time
import urllib.error
import urllib.request

PORT = 18080
API = f"http://127.0.0.1:{PORT}/api/v1"
REPLY = "fake-llm says hello"
RATES = ("input_per_1m", "cached_input_per_1m", "cache_write_per_1m", "output_per_1m")


def kubectl(*args):
    return subprocess.run(["kubectl", *args], check=True, stdout=subprocess.PIPE, text=True).stdout


def show(*args):
    print(subprocess.run(["kubectl", *args], capture_output=True, text=True).stdout, flush=True)


def call(token, method, path, body=None):
    request = urllib.request.Request(
        API + path, method=method, data=None if body is None else json.dumps(body).encode(),
        headers={"Authorization": f"Bearer {token}", "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(request, timeout=60) as response:
            return json.loads(response.read() or b"null")
    except urllib.error.HTTPError as error:
        sys.exit(f"{method} {path} answered {error.code}: {error.read().decode()}")


def wait_for_api():
    for _ in range(30):
        try:
            urllib.request.urlopen(API + "/versionz", timeout=5)
            return
        except OSError:
            time.sleep(1)
    sys.exit("the console never answered")


def wait_for_squad(squad_id):
    for _ in range(60):
        ready = kubectl("-n", "skquad", "get", "squads.skquad.io", f"squad-{squad_id}",
                        "--ignore-not-found", "-o", "jsonpath={.status.ready}")
        if ready == "true":
            return
        time.sleep(2)
    sys.exit("the squad's namespace was never ready")


def ask_agent(want):
    token = kubectl("-n", "skquad", "create", "token", "skquad-admin",
                    "--audience=skquad-console", "--duration=1h").strip()
    wait_for_api()
    name = f"smoke-{int(time.time())}"
    call(token, "GET", "/squads")
    me = next(u["id"] for u in call(token, "GET", "/users") if u["role"] == "platform_admin")
    provider = call(token, "POST", "/registry/ai-providers", {
        "name": name, "kind": "openai", "api_key": "not-a-key",
        "base_url": "http://fake-llm.fake-llm.svc/v1"})
    model = call(token, "POST", "/ai-models", {
        "provider_id": provider["id"], "model_name": "fake",
        "context_window": 128000, "supports_tools": True, "pricing": dict.fromkeys(RATES, 0)})
    call(token, "PUT", f"/users/{me}/models", {"model_ids": [model["id"]]})
    squad = call(token, "POST", "/squads", {"name": name, "mission": "Answer one message."})
    wait_for_squad(squad["id"])
    agent = call(token, "POST", f"/squads/{squad['id']}/agents", {
        "name": name, "role": "tester", "ai_model_id": model["id"]})
    call(token, "POST", f"/agents/{agent['id']}/chat", {"message": "hello"})
    print(f"asked agent {agent['id']} in {squad['namespace']}", flush=True)

    chat = f"/agents/{agent['id']}/chat"
    for _ in range(60):
        if REPLY in json.dumps(call(token, "GET", chat)):
            break
        time.sleep(5)
    else:
        show("-n", squad["namespace"], "describe", "pods")
        show("-n", squad["namespace"], "logs", "-l", "skquad.io/agent-id", "--all-containers", "--tail=60")
        sys.exit(f"the agent did not answer: {json.dumps(call(token, 'GET', chat))}")
    show("-n", squad["namespace"], "get", "pods")
    print("the agent answered")

    pods = json.loads(kubectl("-n", squad["namespace"], "get", "pods", "-l", "skquad.io/agent-id", "-o", "json"))
    guards = {c["name"] for p in pods["items"] for c in p["spec"].get("initContainers", [])}
    guarded = "netpol-guard" in guards
    if not pods["items"] or guarded != (want == "isolated"):
        sys.exit(f"expected {want}, but the agent's init containers are {sorted(guards)}")
    print(f"it started {'behind' if guarded else 'without'} netpol-guard")


def main():
    if sys.argv[1:] not in (["isolated"], ["open"]):
        sys.exit(__doc__)
    manifest = pathlib.Path(__file__).with_name("fake-llm.yaml")
    kubectl("apply", "-f", str(manifest))
    kubectl("-n", "fake-llm", "wait", "--for=condition=Ready", "pod/fake-llm", "--timeout=180s")
    forward = subprocess.Popen(
        ["kubectl", "-n", "skquad", "port-forward", "svc/skquad-web", f"{PORT}:80"],
        stdout=subprocess.DEVNULL)
    try:
        ask_agent(sys.argv[1])
    finally:
        forward.terminate()


if __name__ == "__main__":
    main()
