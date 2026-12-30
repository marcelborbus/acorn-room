package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type nativeConfig struct {
	Room, Acorn, InviteKey, AcornToken, GroupID string
	Bots                                        []acornBot
	RoomCursor                                  int
	LocalCursor                                 int64
}

type nativeGroup struct {
	ThreadID string
	Members  map[string]string
}

type pairedDevice struct {
	Token  string
	Device struct{ ID, Rights string }
}

func bridge(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("bridge", flag.ContinueOnError)
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	configPath := flags.String("config", filepath.Join(dir, "acorn-room", "native.json"), "private native room configuration")
	acornURL := flags.String("acorn", "http://127.0.0.1:7777", "local Acorn server URL for setup")
	handles := flags.String("bots", "", "comma-separated local bot handles to share")
	all := flags.Bool("all-bots", false, "share every local bot on this Acorn server")
	groupName := flags.String("name", "Acorn Room", "name of the new Acorn group")
	if err := flags.Parse(args); err != nil {
		return flagResult(err)
	}
	var config nativeConfig
	err = loadJSON(*configPath, &config)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if (strings.TrimSpace(*handles) != "") == *all {
			return errors.New("choose --bots handle1,handle2 or --all-bots")
		}
		config, err = prepareNativeBridge(ctx, *configPath, *acornURL, *groupName, *handles, *all)
		if err != nil {
			return err
		}
	case err != nil:
		return err
	case *handles != "" || *all:
		return errors.New("this bridge is already configured; resume it with just --config")
	}
	return runNativeBridge(ctx, *configPath, config)
}

func splitInvite(raw string) (string, string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Fragment == "" {
		return "", "", errors.New("use the full private room invite, including the part after #")
	}
	key := parsed.Fragment
	parsed.Fragment, parsed.RawFragment = "", ""
	base, err := endpoint(parsed.String())
	return base, key, err
}

func pairDevice(ctx context.Context, acorn service, code, name, rights string) (pairedDevice, error) {
	var pair pairedDevice
	payload := map[string]string{"code": code, "deviceName": name, "platform": "cli"}
	if err := (service{base: acorn.base}).call(ctx, "POST", "/api/pair", payload, &pair); err != nil {
		return pair, err
	}
	if pair.Token == "" || pair.Device.ID == "" || pair.Device.Rights != rights {
		revokeDevice(ctx, acorn.base, pair)
		return pair, fmt.Errorf("Acorn must issue a %s device for this step", rights)
	}
	return pair, nil
}

func revokeDevice(ctx context.Context, base string, pair pairedDevice) {
	if pair.Token != "" && pair.Device.ID != "" {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		err := (service{base, pair.Token}).call(ctx, "DELETE", "/api/devices/"+url.PathEscape(pair.Device.ID), nil, nil)
		if err != nil {
			log.Printf("Could not remove temporary local Acorn device: %v", err)
		}
	}
}

func prepareNativeBridge(ctx context.Context, path, acornURL, name, handles string, all bool) (nativeConfig, error) {
	var config nativeConfig
	acornBase, err := endpoint(acornURL)
	if err != nil {
		return config, err
	}
	var extension struct{ Version int }
	if err := (service{base: acornBase}).call(ctx, "GET", "/api/acorn-room", nil, &extension); err != nil || extension.Version != 1 {
		return config, errors.New("this Acorn server needs the Acorn Room native bridge extension")
	}
	invite, err := secret("ACORN_ROOM_INVITE", "Private Acorn Room invite URL: ")
	if err != nil {
		return config, err
	}
	room, key, err := splitInvite(invite)
	if err != nil {
		return config, err
	}
	hub := service{room, key}
	var snapshot bridgeSnapshot
	if err := hub.call(ctx, "GET", "/api/bridge", nil, &snapshot); err != nil {
		return config, fmt.Errorf("verify room invite and server support: %w", err)
	}
	code, err := secret("ACORN_ROOM_OWNER_CODE", "Full-access pairing code from your local Acorn (used once for setup): ")
	if err != nil {
		return config, err
	}
	owner, err := pairDevice(ctx, service{base: acornBase}, code, "Acorn Room setup (temporary)", "all")
	if err != nil {
		return config, fmt.Errorf("pair temporary setup device: %w", err)
	}
	defer revokeDevice(ctx, acornBase, owner)
	admin := service{acornBase, owner.Token}
	var available []acornBot
	if err := admin.call(ctx, "GET", "/api/bots", nil, &available); err != nil {
		return config, err
	}
	bots, err := selectNativeBots(available, handles, all)
	if err != nil {
		return config, err
	}
	roster := roomProfiles(bots)
	var pairing struct{ Code string }
	if err := admin.call(ctx, "POST", "/api/devices/pairing-code", map[string]string{"rights": "chat"}, &pairing); err != nil {
		return config, err
	}
	device, err := pairDevice(ctx, admin, pairing.Code, "Acorn Room native connector", "chat")
	if err != nil {
		return config, err
	}
	saved := false
	defer func() {
		if !saved {
			revokeDevice(ctx, acornBase, device)
		}
	}()
	id := digest(room)[:32]
	var group struct{ ID string }
	input := map[string]string{"id": id, "deviceId": device.Device.ID, "name": name}
	if err := admin.call(ctx, "POST", "/api/acorn-room", input, &group); err != nil {
		return config, fmt.Errorf("create native group: %w", err)
	}
	if group.ID == "" {
		return config, errors.New("Acorn did not return a native group")
	}
	config = nativeConfig{Room: room, InviteKey: key, Acorn: acornBase, AcornToken: device.Token, GroupID: group.ID, Bots: bots}
	if err := newJSON(path, config); err != nil {
		return config, err
	}
	saved = true
	if err := hub.call(ctx, "PUT", "/api/bridge/roster", roster, nil); err != nil {
		return config, fmt.Errorf("publish room bot roster (resume with --config): %w", err)
	}
	return config, nil
}

func roomProfiles(bots []acornBot) []roomBot {
	roster := make([]roomBot, 0, len(bots))
	for _, bot := range bots {
		roster = append(roster, roomBot{Handle: bot.Handle, Name: bot.Name})
	}
	return roster
}

func selectNativeBots(available []acornBot, handles string, all bool) ([]acornBot, error) {
	var selected []acornBot
	wanted := strings.Split(handles, ",")
	if !all {
		for i, handle := range wanted {
			wanted[i] = strings.TrimPrefix(strings.TrimSpace(handle), "@")
			if !localHandle.MatchString(wanted[i]) {
				return nil, fmt.Errorf("invalid local bot handle %q", wanted[i])
			}
		}
	}
	for _, bot := range available {
		if strings.HasPrefix(bot.ID, "acorn-room-peer-") {
			continue
		}
		if all || slices.Contains(wanted, bot.Handle) {
			selected = append(selected, bot)
		}
	}
	if !all {
		for _, handle := range wanted {
			if !slices.ContainsFunc(selected, func(b acornBot) bool { return b.Handle == handle }) {
				return nil, fmt.Errorf("local bot @%s was not found", handle)
			}
		}
	}
	if len(selected) == 0 || len(selected) > 10 {
		return nil, errors.New("select 1 to 10 local bots; a shared group has 10 slots total")
	}
	slices.SortFunc(selected, func(a, b acornBot) int { return strings.Compare(a.Handle, b.Handle) })
	return selected, nil
}

type bridgeMember struct {
	Alias, Handle, Name string
	Local               bool
}

type nativeItem struct {
	ID, Kind, Text, Status string
	Seq                    int64
	Data                   struct {
		Mentions []struct{ Kind, ID string }
	}
}

func runNativeBridge(ctx context.Context, path string, config nativeConfig) error {
	hub := service{config.Room, config.InviteKey}
	acorn := service{config.Acorn, config.AcornToken}
	if !nativeExtensionAvailable(ctx, acorn) {
		log.Print("Native Acorn Room connector stopped because the server extension is unavailable.")
		return nil
	}
	if err := hub.call(ctx, "PUT", "/api/bridge/roster", roomProfiles(config.Bots), nil); err != nil {
		return fmt.Errorf("publish room roster: %w", err)
	}
	bridgePath := "/api/acorn-room/" + url.PathEscape(config.GroupID)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var group nativeGroup
	var lastRoster []roomBot
	workers := make(map[string]context.CancelFunc)
	for ctx.Err() == nil {
		err := syncNativeBridge(ctx, path, &config, hub, acorn, bridgePath, &group, &lastRoster, workers)
		if err != nil && ctx.Err() == nil {
			var status statusError
			if errors.As(err, &status) && (status.code == http.StatusUnauthorized || status.code == http.StatusForbidden) {
				return err
			}
			if errors.As(err, &status) && status.code == http.StatusNotFound && !nativeExtensionAvailable(ctx, acorn) {
				log.Print("Native Acorn Room connector stopped after the server extension was removed.")
				return nil
			}
			log.Printf("Native room sync failed, retrying: %v", err)
		}
		tick(ctx, 1500*time.Millisecond)
	}
	return nil
}

func nativeExtensionAvailable(ctx context.Context, acorn service) bool {
	var capability struct{ Version int }
	err := acorn.call(ctx, "GET", "/api/acorn-room", nil, &capability)
	var status statusError
	if errors.As(err, &status) && status.code == http.StatusNotFound {
		return false
	}
	// A temporary transport failure is handled by the regular connector retry loop.
	return err != nil || capability.Version == 1
}

func syncNativeBridge(ctx context.Context, path string, config *nativeConfig, hub, acorn service, bridgePath string,
	group *nativeGroup, lastRoster *[]roomBot, workers map[string]context.CancelFunc) error {
	var snapshot bridgeSnapshot
	if err := hub.call(ctx, "GET", "/api/bridge?after="+strconv.Itoa(config.RoomCursor), nil, &snapshot); err != nil {
		return err
	}
	if !slices.Equal(*lastRoster, snapshot.Bots) || group.ThreadID == "" {
		members := make([]bridgeMember, 0, len(snapshot.Bots))
		for _, bot := range snapshot.Bots {
			members = append(members, bridgeMember{Alias: bot.Alias, Handle: bot.Handle, Name: bot.Name, Local: bot.Owner == snapshot.You})
		}
		if err := acorn.call(ctx, "PUT", bridgePath+"/roster", members, group); err != nil {
			return fmt.Errorf("sync local group roster: %w", err)
		}
		*lastRoster = snapshot.Bots
		for alias, stop := range workers {
			if !slices.ContainsFunc(snapshot.Bots, func(b roomBot) bool { return b.Owner == snapshot.You && b.Alias == alias }) {
				stop()
				delete(workers, alias)
			}
		}
		for _, bot := range snapshot.Bots {
			if bot.Owner != snapshot.You || workers[bot.Alias] != nil {
				continue
			}
			for _, local := range config.Bots {
				if local.Handle != bot.Handle {
					continue
				}
				worker, stop := context.WithCancel(ctx)
				workers[bot.Alias] = stop
				go func() {
					if err := runConnector(worker, hub, acorn, local.ThreadID, bot.Alias); err != nil {
						log.Printf("Room bot @%s stopped: %v", bot.Alias, err)
					}
				}()
			}
		}
		log.Printf("Native Acorn Room group synchronized with %d bot(s)", len(members))
	}
	if err := publishLocalMessages(ctx, path, config, hub, acorn, group, snapshot.Bots); err != nil {
		return err
	}
	for _, msg := range snapshot.Messages {
		if msg.Author == snapshot.You && msg.Origin != "" {
			config.RoomCursor++
			continue
		}
		author := msg.Author
		botID := ""
		if msg.Kind != "human" {
			botID = group.Members[msg.Author]
			author = "@" + msg.Author
		}
		if msg.Bot != "" {
			author += " → @" + msg.Bot
		}
		// Participant names and aliases are bounded independently on the hub.
		runes := []rune(author)
		author = string(runes[:min(80, len(runes))])
		input := map[string]string{"id": msg.ID, "author": author, "botId": botID, "text": msg.Text}
		if err := acorn.call(ctx, "POST", bridgePath+"/messages", input, nil); err != nil {
			return fmt.Errorf("mirror a shared room message: %w", err)
		}
		config.RoomCursor++
	}
	if len(snapshot.Messages) > 0 {
		return saveJSON(path, config)
	}
	return nil
}

func publishLocalMessages(ctx context.Context, path string, config *nativeConfig, hub, acorn service, group *nativeGroup, roster []roomBot) error {
	var page struct{ Items []nativeItem }
	cursor := "after=" + strconv.FormatInt(config.LocalCursor, 10)
	if config.LocalCursor == 0 {
		// Acorn interprets after=0 as the latest page. Start at the first item instead.
		cursor = "before=2"
	}
	threadPath := "/api/threads/" + url.PathEscape(group.ThreadID) + "/items?limit=100&" + cursor
	if err := acorn.call(ctx, "GET", threadPath, nil, &page); err != nil {
		return fmt.Errorf("read native room messages: %w", err)
	}
	for _, item := range page.Items {
		if item.Kind == "user_message" && item.Status == "done" {
			target := nativeTarget(item, group.Members, roster)
			input := map[string]string{"id": item.ID, "text": item.Text, "bot": target}
			if err := hub.call(ctx, "POST", "/api/bridge/messages", input, nil); err != nil {
				return fmt.Errorf("send native message to shared room: %w", err)
			}
		}
		config.LocalCursor = item.Seq
	}
	if len(page.Items) > 0 {
		return saveJSON(path, config)
	}
	return nil
}

func nativeTarget(item nativeItem, members map[string]string, roster []roomBot) string {
	for _, mention := range item.Data.Mentions {
		if mention.Kind == "bot" {
			for _, bot := range roster {
				if members[bot.Alias] == mention.ID || bot.Alias == mention.ID {
					return bot.Alias
				}
			}
		}
	}
	text := strings.TrimSpace(item.Text)
	if !strings.HasPrefix(text, "@") {
		return ""
	}
	fields := strings.Fields(text)
	mention := strings.TrimRight(strings.TrimPrefix(fields[0], "@"), ":,.!?")
	var match string
	for _, bot := range roster {
		if bot.Alias == mention {
			return bot.Alias
		}
		if bot.Handle == mention {
			if match != "" {
				return ""
			}
			match = bot.Alias
		}
	}
	return match
}
