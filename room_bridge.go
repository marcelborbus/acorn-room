package main

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

var localHandle = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
var aliasCharacters = regexp.MustCompile(`[^a-z0-9-]+`)

type roomBot struct {
	Handle string `json:"handle"`
	Name   string `json:"name"`
	Owner  string `json:"owner,omitempty"`
	Alias  string `json:"alias,omitempty"`
}

type bridgeSnapshot struct {
	You      string    `json:"you"`
	Bots     []roomBot `json:"bots"`
	Messages []message `json:"messages"`
	Next     int       `json:"next"`
}

func (s roomState) roster() []roomBot {
	bots := []roomBot{}
	for _, list := range s.Roster {
		bots = append(bots, list...)
	}
	slices.SortFunc(bots, func(a, b roomBot) int { return strings.Compare(a.Alias, b.Alias) })
	return bots
}

func (s roomState) hasBot(alias string) bool {
	return slices.Contains(mapValues(s.Bots), alias) ||
		slices.ContainsFunc(s.roster(), func(b roomBot) bool { return b.Alias == alias })
}

func (r *room) authorizeBot(w http.ResponseWriter, req *http.Request) string {
	alias := req.URL.Query().Get("bot")
	if alias == "" {
		return authorize(w, req, r.data.Bots)
	}
	owner := authorize(w, req, r.data.People)
	if owner == "" {
		return ""
	}
	for _, bot := range r.data.Roster[owner] {
		if bot.Alias == alias {
			return alias
		}
	}
	http.Error(w, "This participant does not own that bot", http.StatusForbidden)
	return ""
}

func (r *room) bridgeSnapshot(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	owner := authorize(w, req, r.data.People)
	if owner == "" {
		return
	}
	offset := 0
	if raw := req.URL.Query().Get("after"); raw != "" {
		var err error
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 || offset > len(r.data.Messages) {
			http.Error(w, "Invalid room message cursor", http.StatusBadRequest)
			return
		}
	}
	end := min(len(r.data.Messages), offset+100)
	reply(w, bridgeSnapshot{You: owner, Bots: r.data.roster(), Messages: r.data.Messages[offset:end], Next: end})
}

func (r *room) registerRoster(w http.ResponseWriter, req *http.Request) {
	var list []roomBot
	if !readBody(w, req, &list) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	owner := authorize(w, req, r.data.People)
	if owner == "" {
		return
	}
	current := r.data.Roster[owner]
	if len(r.data.roster())-len(current)+len(list) > 10 {
		http.Error(w, "An Acorn group supports up to 10 shared bots", http.StatusConflict)
		return
	}
	taken := make(map[string]bool)
	for _, alias := range r.data.Bots {
		taken[alias] = true
	}
	aliases := make(map[string]string)
	for _, bot := range r.data.roster() {
		taken[bot.Alias] = true
		if bot.Owner == owner {
			aliases[bot.Handle] = bot.Alias
		}
	}
	seen := make(map[string]bool)
	for i, bot := range list {
		if !localHandle.MatchString(bot.Handle) || seen[bot.Handle] || strings.TrimSpace(bot.Name) == "" || utf8.RuneCountInString(bot.Name) > 80 {
			http.Error(w, "Use distinct Acorn handles and display names of up to 80 characters", http.StatusBadRequest)
			return
		}
		seen[bot.Handle] = true
		alias := aliases[bot.Handle]
		if alias == "" {
			alias = allocateAlias(owner, bot.Handle, taken)
		}
		taken[alias] = true
		list[i] = roomBot{Handle: bot.Handle, Name: bot.Name, Owner: owner, Alias: alias}
	}
	for _, work := range r.data.Jobs {
		if !work.Done && slices.ContainsFunc(current, func(bot roomBot) bool {
			return bot.Alias == work.Bot && !seen[bot.Handle]
		}) {
			http.Error(w, "A removed bot still has pending room requests", http.StatusConflict)
			return
		}
	}
	if slices.Equal(current, list) {
		reply(w, r.data.roster())
		return
	}
	next := r.data
	next.Roster = maps.Clone(next.Roster)
	if next.Roster == nil {
		next.Roster = make(map[string][]roomBot)
	}
	next.Roster[owner] = list
	if err := r.commit(next); err != nil {
		http.Error(w, "Could not save room roster", http.StatusInternalServerError)
		return
	}
	reply(w, next.roster())
}

func allocateAlias(owner, handle string, taken map[string]bool) string {
	owner = strings.Trim(aliasCharacters.ReplaceAllString(strings.ToLower(owner), "-"), "-")
	handle = strings.Trim(aliasCharacters.ReplaceAllString(handle, "-"), "-")
	base := "bot-" + owner + "-" + handle
	if owner != "" && owner[0] >= 'a' && owner[0] <= 'z' {
		base = owner + "-" + handle
	}
	base = strings.TrimRight(base[:min(len(base), 32)], "-")
	for suffix := 2; taken[base]; suffix++ {
		tail := fmt.Sprintf("-%d", suffix)
		candidate := strings.TrimRight(base[:min(len(base), 32-len(tail))], "-") + tail
		if !taken[candidate] {
			return candidate
		}
	}
	return base
}

func (r *room) sendBridge(w http.ResponseWriter, req *http.Request) {
	var input struct{ ID, Text, Bot string }
	if !readBody(w, req, &input) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	author := authorize(w, req, r.data.People)
	if author == "" {
		return
	}
	if strings.TrimSpace(input.ID) == "" {
		http.Error(w, "Missing native message ID", http.StatusBadRequest)
		return
	}
	r.addMessage(w, author, "native:"+input.ID, input.Text, input.Bot, input.ID)
}
