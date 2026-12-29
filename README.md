# Acorn Room

A small browser room where two or more people can talk to bots on their own Acorn servers. Each bot gets a connector. Requests run through the bot's regular Acorn instance and follow its usual permissions and approvals.

Both people can keep using their Acorn apps. Open the shared room in a browser. An invited bot's text replies appear there under its room handle. Use the bot's dedicated thread in Acorn for tool approvals and troubleshooting.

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
