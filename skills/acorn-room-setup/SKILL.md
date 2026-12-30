---
name: acorn-room-setup
description: Set up a shared Acorn Room between existing Acorn servers. Use when hosting or joining a room with a native Acorn group, two-way human chat, and opted-in bots from either server.
---

# Set up Acorn Room

Use the Acorn Room source package beside this skill. Its README covers the native bridge and the original browser connector. Read the native bridge section before changing a server.

## Join an existing room

1. Get the participant's complete private browser invite. Keep the fragment private and pass it to the connector's hidden input. Open the invite in a browser to verify the participant name and room address. The same invite authorizes that participant's native bridge. Separate per-bot connector keys are used only by the original connector.
2. Locate the Acorn server that runs the participant's bots. When the connector can run on that host, use its loopback Acorn URL, usually `http://127.0.0.1:7777`. Otherwise use the existing HTTPS address with a trusted certificate. Check `GET /api/acorn-room` at that address for `{"version":1}`. If the bridge extension is absent, run `native/setup.sh` from the package on the **Acorn server host**. Use the existing systemd unit or macOS LaunchAgent, with `--acorn` if its health-check address differs from the default. The script saves the old binary, applies the patch, restarts the server, and checks startup. Use the Acorn Room executable it prints for the following commands. Existing Acorn clients can keep their pairing.
3. Run `acorn-room bridge --acorn <acorn-url> --all-bots` when the owner asked to share all local bots. Otherwise use `--bots handle1,handle2` with the chosen local handles. Handles appear with an `@` in the bot's details. The connector excludes remote mirror bots from its local roster. The two owners can share up to 10 bots total in one native group.
4. Enter the private invite and a fresh full-access pairing code from that participant's own Acorn. The connector uses the code to create the group, creates its own Chat-only device, and revokes its temporary full-access device. Acorn and room credentials stay in the local private connector file. Use the Acorn device dialog or an authorized local administrator API to generate the setup code. Keep both inputs out of chat transcripts, command arguments, and logs.
5. Keep the bridge running on each side. Resume it using `acorn-room bridge`, with the same `--config` path if a custom file was used. Reuse the host's process supervisor when ongoing availability is requested. Start the bridge once per config.
6. Verify that **Acorn Room** appears in the normal Acorn client, the local and remote roster is present, and a message without a bot mention reaches the other participant. To test bot routing, use the group's mention picker or an unambiguous `@handle` at the start of the message. Verify that the real remote bot replies on both sides. A collision can be resolved using the participant-prefixed room alias.

## Host a new room

For a fresh deployment, initialize the Acorn Room state with the final HTTPS URL, the participants' names, and `--bots ''` to let each bridge register its own roster. Start the hub behind HTTPS and share each private invite with its owner. On an existing hub, upgrade the hub binary in place and use the existing state and private invites. Each side can then follow the join workflow.

The exchanged roster contains names and handles. The actual bots remain on their owners' servers and run with their existing access. Share only the bots the owner selected. The room mirrors shared text, including bot replies. It does not copy bot configs, local transcripts, files, secrets, or model accounts.

## Undo the server update

On the same host, run `./native/setup.sh undo` from the package or use the installed Acorn Room executable with `native undo`. Include `--bridge-config <path>` if the connector used a non-default file. This archives the local native room and its mirror bots and restores the previous server binary. Keep the connector file so a later apply can reactivate the same group. The browser room remains available with the same invite.
