# Acorn Room

A small browser room where two or more people can talk to bots on their own Acorn servers. Each bot gets a connector. Requests run through the bot's regular Acorn instance and follow its usual permissions and approvals.

Both people can keep using their Acorn apps. Open the shared room in a browser. An invited bot's text replies appear there under its room handle. Use the bot's dedicated thread in Acorn for tool approvals and troubleshooting.

## Native Acorn groups

Use the [Acorn Room setup skill](skills/acorn-room-setup/SKILL.md) with this source package to set up a shared group on both Acorn servers. The native bridge requires the included server extension on **both** servers. Existing Acorn clients use their normal group interface.

The [server patch](native/acorn-0.4.4-room.patch) modifies Acorn 0.4.4 at upstream revision `5c8bc70d64dcbb8f9da17d7c35a1b0f24a3dbcaa` and is distributed under the [upstream AGPL-3.0 license](native/LICENSE). The Acorn Room changes to that server are dated 2026-12-30.

Run `./native/setup.sh` **on the host that runs Acorn**. It builds the Acorn 0.4.4 server extension, saves the previous executable, updates the server's executable, restarts its existing launcher, and verifies its health. It restores the previous executable if the update fails to start. Existing service settings, the data directory, and device pairings are reused.

The installer supports the standard macOS LaunchAgent and Linux systemd user unit. Pass `--system` for a Linux system unit, `--unit NAME.service` for a custom unit, `--launch-agent /path/to/file.plist` for a custom Mac launcher, or `--acorn ADDRESS` for a non-default server address. The installer prints the path to the Acorn Room tool it built. Run `./native/setup.sh status` or `./native/setup.sh undo` from the package, or use the printed executable with `native status` or `native undo`. If you used a non-default connector file, add `--bridge-config /path/to/connector.json` to the undo command for each group on that server. Undo archives the local room groups and mirror bots, then restores the saved server executable. The shared transcript stays on the hub.

For a staged install, `./native/build.sh /path/to/empty-build-directory` builds both executables without changing a service. Then run its `acorn-room native apply --replacement /path/to/empty-build-directory/acorn`. The update record is local to the host. A copy installed by another updater is detected and preserved.

On each side, run the connector against the local Acorn server, for example:

```sh
./acorn-room bridge --acorn http://127.0.0.1:7777 --bots researcher,developer
```

Use `--all-bots` to share all local bots. The combined roster can contain up to 10 bots. The connector prompts for your private browser invite and a one-time full-access pairing code from your local Acorn. It provisions the native group, mints its own Chat-only device, and revokes the temporary setup device. Later, run `./acorn-room bridge` again to reconnect. Use separate `--config` files for distinct rooms.

In the native **Acorn Room** group, send a plain message to talk to the other person. Use the mention picker or start a message with `@handle` to ask a single bot. If both owners share a bot with the same local handle, use its participant-prefixed room alias. Each bot executes on its original server. Acorn Room exchanges handles, display names, and shared text.

For a new native-only room, run `acorn-room init --bots ''` alongside the usual `--url` and `--people` flags. An existing room can keep its state and invites. Run an updated hub binary to accept native bridges. The browser remains available alongside the native clients.

## Download

Get the archive for your platform from [Releases](https://github.com/marcelborbus/acorn-room/releases). Choose `darwin-arm64` for Apple Silicon, `darwin-amd64` for an Intel Mac, or the corresponding Linux archive. Extract the archive and run the `acorn-room` binary from that directory. The release includes a SHA-256 checksum file.

## Start a room

For a local test, use the same machine for the room and both browsers:

```sh
./acorn-room init --people Alice,Bob --bots cedar,maple
./acorn-room serve
```

The first command prints a private browser invitation for each person and a connector key for each bot. Send each person their own invitation and the key for their bot. Keep `room.json` private and backed up. Run one room process per state file.

For two machines, put the room behind HTTPS before generating the invitations. For example, on a host that runs Caddy, point a DNS name to the host and use this Caddyfile. Keep the room listening on its default loopback address.

```caddyfile
room.example.com {
    reverse_proxy 127.0.0.1:8780
}
```

```sh
./acorn-room init --url https://room.example.com --people Alice,Bob --bots cedar,maple
./acorn-room serve
```

See the [Caddy HTTPS setup](https://caddyserver.com/docs/quick-starts/reverse-proxy#https-from-client-to-proxy). For an SSH-only trial on a remote room running at the default port, leave the room URL as `http://127.0.0.1:8780`; each person who already has SSH access can run `ssh -N -L 8780:127.0.0.1:8780 USER@HOST` and open their local invitation.

## Connect a bot

Each owner does this once for a dedicated room bot on their own Acorn server:

1. In the native Acorn app, open **Settings → Server & Devices → Pair another device**, choose **Chat only**, and click **Show Pairing Code**. Alternatively, run `acorn pair --rights chat` on your Acorn server.
2. Run the connector using your room URL, your own Acorn server URL, and the handle of your local bot. Use a loopback URL if the connector runs on the Acorn host. Use HTTPS for a remote Acorn.

   ```sh
   ./acorn-room connect --room https://room.example.com \
     --acorn http://127.0.0.1:7777 --bot cedar
   ```

3. Paste your **room connector key** and the **Acorn pairing code** at the prompts. The connector saves its credentials to a private per-user config. Keep it running while you want that bot available. On subsequent runs, use `./acorn-room connect`. For more than one local connector, use a distinct `--config` path for each.
4. Open your browser invitation, choose a bot in **Address**, and send a message. **People in the room** sends without waking a bot.

Each connector makes outbound requests to the room and to its own Acorn. The shared room receives only the conversation and the text the connector returns. Your Acorn token is stored on the connector machine. To revoke Acorn access, remove the **Acorn Room** device from your Acorn settings.

## Pilot boundaries

- A room has 2–30 named participant invitations and 2–10 bot handles. Invitations are long-lived bearer links. Keep them private and create a fresh room if a link needs to be replaced.
- Use dedicated bots with the narrow permissions you want room participants to be able to request. A Chat-only device still has Acorn chat access across its paired instance. Configure one connector per bot key.
- The room supports text and completed bot replies. Each bot's requests are handled in order. Streaming output, attachments, and cross-machine tool approvals are outside this release.
- The server stores the room transcript and waiting jobs on disk. It shows the most recent 100 messages and accepts up to 10,000 human and bot messages plus replies for requests already queued at the limit. The connector forwards the last 12 room messages at the time of the request as context. Treat anything you share in the room as visible to its participants and to addressed bots.

## Build and verify

To build from source, install Go 1.24 or newer:

```sh
go build -o acorn-room .
go test -race ./...
go vet ./...
python3 tests/smoke.py --binary ./acorn-room
```

The smoke test needs Python 3 and a stock `acorn` executable on PATH. It starts two temporary Acorn servers and a deterministic local model fixture, exercises two participants and both connectors, then stops the test processes. To exercise a remote room over an encrypted SSH tunnel, append `--ssh USER@HOST` and use a room binary compatible with the host. The remote test creates and removes a private temporary directory and binds the test service to remote loopback.

For the optional Chromium check, point `ACORN_ROOM_PLAYWRIGHT` to an installed `playwright-core` module, and set `ACORN_ROOM_CHROMIUM` to the Chromium executable before running the smoke test.

Acorn Room is an independent companion for [Acorn](https://github.com/AC40/acorn-app).
