#!/usr/bin/env python3
"""Exercise the reversible native server update against an isolated systemd user unit."""
import argparse
import contextlib
import json
import os
import pathlib
import shutil
import subprocess
import tempfile
import uuid

from smoke import port, request, wait_for


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--room", required=True)
    parser.add_argument("--original", required=True)
    parser.add_argument("--replacement", required=True)
    parser.add_argument("--check-failed-update", action="store_true")
    args = parser.parse_args()
    unit = f"acorn-room-update-test-{uuid.uuid4().hex[:8]}.service"
    with tempfile.TemporaryDirectory(prefix="acorn-native-update-") as directory, contextlib.ExitStack() as cleanup:
        tmp = pathlib.Path(directory)
        binary = tmp / "acorn"
        config = tmp / "native.json"
        state = tmp / "update.json"
        data = tmp / "data"
        address = f"127.0.0.1:{port()}"
        acorn = f"http://{address}"
        room = f"http://127.0.0.1:{port()}"
        shutil.copy2(args.original, binary)
        subprocess.run([binary, "setup", "--data", data, "--addr", address, "--no-pair-code"],
                       check=True, stdout=subprocess.DEVNULL)
        code = subprocess.check_output([binary, "pair", "--data", data, "--code-only"], text=True).strip()
        subprocess.run(["systemd-run", "--user", f"--unit={unit}", binary, "serve", "--data", data, "--addr", address], check=True)
        cleanup.callback(subprocess.run, ["systemctl", "--user", "stop", unit], check=False)
        wait_for(lambda: request(acorn, "/api/info"))
        admin = request(acorn, "/api/pair", body={"code": code, "platform": "cli"})["token"]
        request(acorn, "/api/bots", admin, {
            "name": "Fixture", "handle": "fixture",
            "brain": {"kind": "api", "provider": "openrouter", "model": "fixture"},
            "permissions": {}, "secretIds": [], "connectionIds": [],
        })
        invites = subprocess.check_output([args.room, "init", "--state", tmp / "room.json", "--url", room, "--bots", ""],
                                          text=True).splitlines()
        hub = subprocess.Popen([args.room, "serve", "--state", tmp / "room.json", "--listen", room[7:]])
        cleanup.callback(stop, hub)
        invite = invites[0].split(": ", 1)[1]
        peer_key = invites[1].rsplit("#", 1)[1]
        wait_for(lambda: request(room, "/api/room", peer_key))
        request(room, "/api/bridge/roster", peer_key, [{"handle": "peer", "name": "Peer"}], "PUT")
        update = [args.room, "native"]
        apply = ["apply", "--replacement", args.replacement, "--state", state, "--unit", unit, "--acorn", acorn]
        if args.check_failed_update:
            invalid = tmp / "missing-extension"
            shutil.copy2(args.original, invalid)
            with invalid.open("ab") as candidate:
                candidate.write(b"rollback test")
            rejected = apply.copy()
            rejected[2] = invalid
            failure = subprocess.run(update + rejected, capture_output=True, text=True)
            assert failure.returncode and "the previous server was restored" in failure.stderr, failure.stderr
            assert binary.read_bytes() == pathlib.Path(args.original).read_bytes()
            assert request(acorn, "/api/info")
            print("Passed: a replacement without the extension was rejected and the original restarted.")
        subprocess.run(update + apply, check=True)
        assert request(acorn, "/api/acorn-room") == {"version": 1}
        owner = request(acorn, "/api/devices/pairing-code", admin, {"rights": "all"})["code"]
        bridge = subprocess.Popen([args.room, "bridge", "--acorn", acorn, "--all-bots", "--config", config],
                  env={**os.environ, "ACORN_ROOM_INVITE": invite, "ACORN_ROOM_OWNER_CODE": owner})
        cleanup.callback(stop, bridge)
        group = wait_for(lambda: next((g for g in request(acorn, "/api/groups", admin) if len(g["memberIds"]) == 2), None))
        thread = group["threadId"]
        request(acorn, f"/api/threads/{thread}/messages", admin, {"text": "Survives rollback", "clientId": "before-undo"})
        key = invite.rsplit("#", 1)[1]
        wait_for(lambda: request(room, "/api/room", key)["messages"])
        stop(bridge)
        subprocess.run(update + ["undo", "--state", state, "--bridge-config", config], check=True)
        assert binary.read_bytes() == pathlib.Path(args.original).read_bytes()
        assert request(acorn, "/api/groups", admin) == []
        assert [bot["handle"] for bot in request(acorn, "/api/bots", admin)] == ["fixture"]
        assert request(room, "/api/room", key)["messages"][0]["text"] == "Survives rollback"
        subprocess.run(update + apply, check=True)
        reopened = request(acorn, "/api/groups", admin)[0]
        assert reopened["threadId"] == thread
        assert len(reopened["memberIds"]) == 2
        assert len(request(acorn, "/api/bots", admin)) == 2
        assert request(acorn, f"/api/threads/{thread}/items", admin)["items"][0]["text"] == "Survives rollback"
        assert json.loads(config.read_text())["GroupID"] == reopened["id"]
        print("Passed: stock service updated, original restored, room archived, and the same group reactivated in place.")


def stop(process):
    if process.poll() is None:
        process.terminate()
        process.wait(timeout=8)


if __name__ == "__main__":
    main()
