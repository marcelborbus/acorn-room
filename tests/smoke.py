#!/usr/bin/env python3
"""Exercise two stock Acorn servers with a deterministic local model server."""
import argparse
import contextlib
import http.server
import json
import os
import pathlib
import re
import shlex
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request


class Model(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_GET(self):
        data = json.dumps({"data": [{"id": "test/room-model", "name": "Room test"}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = json.dumps(body.get("messages", []))
        matches = re.findall(r"smoke-(Alice|Bob)", messages)
        answer = "Reply for " + (matches[-1] if matches else "unknown user")
        chunks = [
            {"choices": [{"index": 0, "delta": {"role": "assistant", "content": answer}}]},
            {"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]},
        ]
        data = "".join("data: " + json.dumps(chunk) + "\n\n" for chunk in chunks) + "data: [DONE]\n\n"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(data.encode())


def request(url, path, key="", body=None, method=None):
    data = json.dumps(body).encode() if body is not None else None
    headers = {"Content-Type": "application/json", "Authorization": "Bearer " + key} if key else {}
    if body is not None:
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url + path, data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=4) as response:
        payload = response.read()
        return json.loads(payload) if payload else None


def wait_for(check, seconds=30):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            result = check()
            if result:
                return result
        except (urllib.error.URLError, ConnectionError, TimeoutError):
            pass
        time.sleep(0.25)
    raise RuntimeError("Timed out waiting for test condition")


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def test_native(room_url, keys, servers):
    def group(server):
        url, token = server
        groups = request(url, "/api/groups", token)
        return next((g for g in groups if g["name"] == "Acorn Room" and len(g["memberIds"]) == 4), None)

    groups = [wait_for(lambda: group(server)) for server in servers]

    def native(index, method, data=None):
        url, token = servers[index]
        thread = groups[index]["threadId"]
        suffix = "/messages" if method == "POST" else "/items"
        return request(url, f"/api/threads/{thread}{suffix}", token, data, method)

    for index, (_, token) in enumerate(servers):
        url = servers[index][0]
        bots = request(url, "/api/bots", token)
        ids = groups[index]["memberIds"]
        assert sum(b["id"].startswith("acorn-room-peer-") for b in bots if b["id"] in ids) == 2

    for index, (url, token) in enumerate(servers):
        devices = request(url, "/api/devices", token)
        assert not any(d["name"] == "Acorn Room setup (temporary)" for d in devices)
        another_alias = ("bob-helper", "alice-helper")[index]
        try:
            request(room_url, "/api/bot/job?bot=" + another_alias, keys[index])
        except urllib.error.HTTPError as error:
            assert error.code == 403
        else:
            raise RuntimeError("One participant acquired the other participant's bot queue")

    native(0, "POST", {"clientId": "alice-human", "text": "Hello Bob"})
    native(1, "POST", {"clientId": "bob-human", "text": "Hello Alice"})
    native(0, "POST", {"clientId": "alice-bot", "text": "@bob-helper smoke-Alice"})
    native(1, "POST", {"clientId": "bob-bot", "text": "@alice-helper smoke-Bob"})

    def room_complete():
        messages = request(room_url, "/api/room", keys[0])["messages"]
        if any(m["kind"] == "error" for m in messages or []):
            raise RuntimeError("One of the remote bots returned a room error")
        if len(messages or []) >= 6:
            return messages

    messages = wait_for(room_complete)
    assert len(messages) == 6, "mirroring duplicated a message"
    assert {(m["author"], m["text"]) for m in messages if m["kind"] == "bot"} == {
        ("bob-helper", "Reply for Alice"), ("alice-helper", "Reply for Bob"),
    }
    for index, other in enumerate(("Bob", "Alice")):
        def mirrored():
            items = native(index, "GET")["items"]
            return items if len(items) == 6 else None
        items = wait_for(mirrored)
        assert any(it.get("text", "").startswith(other + ": Hello") for it in items)
        assert sum(it["kind"] == "user_message" for it in items) == 2
        assert sum(it["text"] in ("Reply for Alice", "Reply for Bob") for it in items) == 2
    print("Passed: two native groups, four bots, duplicate local handles, two human messages, two remote replies, no duplicates.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, help="path to acorn-room")
    parser.add_argument("--acorn", default="acorn")
    parser.add_argument("--native", action="store_true", help="test mirrored native groups with a patched Acorn binary")
    parser.add_argument("--ssh", help="SSH host for an ephemeral room server; Acorn and connectors stay local")
    args = parser.parse_args()
    binary = str(pathlib.Path(args.binary).resolve())
    ssh = ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8"]
    with tempfile.TemporaryDirectory(prefix="acorn-room-smoke-") as directory, contextlib.ExitStack() as stack:
        tmp = pathlib.Path(directory)
        logs = []
        model = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Model)
        stack.callback(model.server_close)
        threading.Thread(target=model.serve_forever, daemon=True).start()
        stack.callback(model.shutdown)
        model_url = f"http://127.0.0.1:{model.server_port}/v1"

        def run(name, argv, env=None):
            path = tmp / f"{name}.log"
            logs.append(path)
            log = stack.enter_context(path.open("wb"))
            proc = subprocess.Popen(argv, stdout=log, stderr=log, env=env)

            def stop():
                if proc.poll() is None:
                    proc.terminate()
                    try:
                        proc.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                        proc.wait()

            stack.callback(stop)
            return proc

        try:
            room_port = port()
            room_url = f"http://127.0.0.1:{room_port}"
            state = tmp / "room.json"
            invites = subprocess.check_output(
                [binary, "init", "--state", str(state), "--url", room_url], text=True
            ).splitlines()
            human_keys = [line.rsplit("#", 1)[1] for line in invites[:2]]
            servers = []
            bot_keys = [line.rsplit(" ", 1)[1] for line in invites[2:]]
            if args.ssh:
                remote = subprocess.check_output(
                    [*ssh, args.ssh, "mktemp -d /tmp/acorn-room-smoke.XXXXXXXX"], text=True
                ).strip()
                assert re.fullmatch(r"/tmp/acorn-room-smoke\.[A-Za-z0-9]+", remote)
                remote_path = shlex.quote(remote)
                cleanup = (
                    f"cd {remote_path} && "
                    'if [ -f pid ]; then read -r p < pid; '
                    f'if [ "$(readlink "/proc/$p/cwd")" = {remote_path} ]; then kill "$p" 2>/dev/null || true; fi; '
                    f"fi; rm -rf -- {remote_path}; test ! -e {remote_path}"
                )
                stack.callback(subprocess.run, [*ssh, args.ssh, cleanup], check=True)
                subprocess.run(["scp", "-q", binary, str(state), f"{args.ssh}:{remote}/"], check=True)
                remote_port = port()
                term = (
                    f"cd {shlex.quote(remote)} && echo $$ > pid && exec timeout 150 "
                    f"./{shlex.quote(pathlib.Path(binary).name)} serve --listen 127.0.0.1:{remote_port}"
                )
                run("room", [*ssh, "-o", "ExitOnForwardFailure=yes", "-L",
                             f"127.0.0.1:{room_port}:127.0.0.1:{remote_port}", args.ssh, term])
            else:
                run("room", [binary, "serve", "--state", str(state), "--listen", f"127.0.0.1:{room_port}"])
            wait_for(lambda: request(room_url, "/api/room", human_keys[0]))
            for handle, bot_key in zip(("cedar", "maple"), bot_keys):
                data = str(tmp / handle)
                address = f"127.0.0.1:{port()}"
                acorn_url = "http://" + address
                subprocess.run([args.acorn, "setup", "--data", data, "--addr", address,
                                "--name", handle, "--no-pair-code"], check=True, stdout=subprocess.DEVNULL)
                setup_code = subprocess.check_output([args.acorn, "pair", "--data", data, "--addr", address,
                                                      "--code-only"], text=True).strip()
                run(handle, [args.acorn, "serve", "--data", data, "--addr", address])
                wait_for(lambda: request(acorn_url, "/api/info"))

                admin = request(acorn_url, "/api/pair", body={"code": setup_code,
                                "deviceName": "Test setup", "platform": "cli"})["token"]
                request(acorn_url, "/api/providers/openrouter", admin, {
                    "apiKey": "local-smoke-fixture", "baseUrl": model_url,
                }, "PUT")
                request(acorn_url, "/api/bots", admin, {
                    "name": handle.title(), "handle": handle, "role": "Room smoke test",
                    "brain": {"kind": "api", "provider": "openrouter", "model": "test/room-model"},
                    "approvalPreset": "careful", "connectionIds": [], "secretIds": [],
                })
                if args.native:
                    request(acorn_url, "/api/bots", admin, {
                        "name": "Helper", "handle": "helper", "role": "Room smoke test",
                        "brain": {"kind": "api", "provider": "openrouter", "model": "test/room-model"},
                        "permissions": {}, "approvalPreset": "careful", "connectionIds": [], "secretIds": [],
                    })
                    servers.append((acorn_url, admin))
                    key = human_keys[len(servers) - 1]
                    code = request(acorn_url, "/api/devices/pairing-code", admin, {"rights": "all"})["code"]
                    run(f"bridge-{handle}", [binary, "bridge", "--acorn", acorn_url, "--all-bots",
                        "--config", str(tmp / f"{handle}.json")],
                        {**os.environ, "ACORN_ROOM_INVITE": f"{room_url}/#{key}", "ACORN_ROOM_OWNER_CODE": code})
                else:
                    code = request(acorn_url, "/api/devices/pairing-code", admin, {"rights": "chat"})["code"]
                    run(f"connector-{handle}", [binary, "connect", "--room", room_url, "--acorn", acorn_url,
                        "--bot", handle, "--config", str(tmp / f"{handle}.json")],
                        {**os.environ, "ACORN_ROOM_KEY": bot_key, "ACORN_PAIR_CODE": code})

            if args.native:
                test_native(room_url, human_keys, servers)
                return

            for key, name, handle in zip(human_keys, ("Alice", "Bob"), ("cedar", "maple")):
                assert request(room_url, "/api/room", key)["you"] == name
                payload = {"id": name, "text": "smoke-" + name, "bot": handle}
                assert request(room_url, "/api/messages", key, payload) == request(room_url, "/api/messages", key, payload)
            for key in human_keys:
                def finished():
                    snapshot = request(room_url, "/api/room", key)
                    messages = snapshot["messages"] or []
                    if any(m["kind"] == "error" for m in messages):
                        raise RuntimeError("An Acorn turn returned a room error")
                    if len(messages) == 4:
                        return messages

                messages = wait_for(finished)
                assert {m["author"]: m["text"] for m in messages} == {
                    "Alice": "smoke-Alice", "Bob": "smoke-Bob", "cedar": "Reply for Alice", "maple": "Reply for Bob",
                }, messages
            try:
                request(room_url, "/api/room", bot_keys[0])
            except urllib.error.HTTPError as error:
                assert error.code == 401
            else:
                raise RuntimeError("Connector acquired human transcript access")
            if os.environ.get("ACORN_ROOM_PLAYWRIGHT") and os.environ.get("ACORN_ROOM_CHROMIUM"):
                subprocess.run(["node", str(pathlib.Path(__file__).with_name("browser.cjs"))],
                               input=json.dumps({"url": room_url, "keys": human_keys}), text=True, check=True)
            print("Passed: two stock Acorn instances, two participant keys, two bot replies, idempotent retry, connector isolation.")
        except Exception:
            for path in logs:
                print(f"--- {path.name} ---")
                print(path.read_text(errors="replace")[-2800:])
            raise


if __name__ == "__main__":
    main()
