package main

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const maxText = 6000

var handlePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

type message struct {
	ID     string    `json:"id"`
	Author string    `json:"author"`
	Kind   string    `json:"kind"`
	Text   string    `json:"text"`
	Bot    string    `json:"bot,omitempty"`
	At     time.Time `json:"at"`
	Origin string    `json:"origin,omitempty"`
}

type job struct {
	ID      string    `json:"id"`
	Bot     string    `json:"bot"`
	Prompt  message   `json:"prompt"`
	Context []message `json:"context,omitempty"`
	Done    bool      `json:"done"`
}

type roomState struct {
	People   map[string]string    `json:"people"`
	Bots     map[string]string    `json:"bots"`
	Messages []message            `json:"messages"`
	Jobs     []job                `json:"jobs"`
	Roster   map[string][]roomBot `json:"roster,omitempty"`
}

type room struct {
	mu   sync.Mutex
	path string
	data roomState
}

func token() string {
	return rand.Text() + rand.Text()
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func loadJSON(path string, value any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errors.New("configuration must be a regular file readable only by its owner (chmod 600)")
	}
	return json.NewDecoder(file).Decode(value)
}

func saveJSON(path string, value any) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".acorn-room-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(value)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func (r *room) commit(next roomState) error {
	if err := saveJSON(r.path, next); err != nil {
		return err
	}
	r.data = next
	return nil
}

//go:embed web/index.html
var indexHTML []byte

//go:embed web/room.js
var roomJS []byte

//go:embed web/room.css
var roomCSS []byte

func (r *room) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", asset("text/html; charset=utf-8", indexHTML))
	mux.HandleFunc("GET /room.js", asset("text/javascript; charset=utf-8", roomJS))
	mux.HandleFunc("GET /room.css", asset("text/css; charset=utf-8", roomCSS))
	mux.HandleFunc("GET /api/room", r.snapshot)
	mux.HandleFunc("POST /api/messages", r.send)
	mux.HandleFunc("GET /api/bot/job", r.nextJob)
	mux.HandleFunc("GET /api/bridge", r.bridgeSnapshot)
	mux.HandleFunc("PUT /api/bridge/roster", r.registerRoster)
	mux.HandleFunc("POST /api/bridge/messages", r.sendBridge)
	mux.HandleFunc("POST /api/bot/job/{id}", r.finish)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		mux.ServeHTTP(w, req)
	})
}

func asset(contentType string, data []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(data)
	}
}

func authorize(w http.ResponseWriter, request *http.Request, allowed map[string]string) string {
	key, ok := strings.CutPrefix(request.Header.Get("Authorization"), "Bearer ")
	if ok {
		if name := allowed[digest(key)]; name != "" {
			return name
		}
	}
	http.Error(w, "Invalid access key", http.StatusUnauthorized)
	return ""
}

func readBody(w http.ResponseWriter, req *http.Request, dst any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, req.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func (r *room) snapshot(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := authorize(w, req, r.data.People)
	if name == "" {
		return
	}
	bots := make([]string, 0, len(r.data.Bots))
	for _, handle := range r.data.Bots {
		bots = append(bots, handle)
	}
	for _, list := range r.data.Roster {
		for _, bot := range list {
			bots = append(bots, bot.Alias)
		}
	}
	slices.Sort(bots)
	waiting := map[string]int{}
	for _, entry := range r.data.Jobs {
		if !entry.Done {
			waiting[entry.Bot]++
		}
	}
	reply(w, struct {
		You      string         `json:"you"`
		Bots     []string       `json:"bots"`
		Messages []message      `json:"messages"`
		Waiting  map[string]int `json:"waiting"`
	}{name, bots, recent(r.data.Messages, 100), waiting})
}

func recent(messages []message, count int) []message {
	return messages[max(0, len(messages)-count):]
}

func (r *room) send(w http.ResponseWriter, req *http.Request) {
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
	r.addMessage(w, author, input.ID, input.Text, input.Bot, "")
}

func (r *room) addMessage(w http.ResponseWriter, author, clientID, body, bot, origin string) {
	if clientID == "" || len(clientID) > 80 || strings.TrimSpace(body) == "" || len(body) > maxText {
		http.Error(w, "Message must be 1–6000 bytes", http.StatusBadRequest)
		return
	}
	id := digest(author + "\x00" + clientID)
	if idx := slices.IndexFunc(r.data.Messages, func(m message) bool { return m.ID == id }); idx >= 0 {
		reply(w, r.data.Messages[idx])
		return
	}
	if bot != "" {
		if !r.data.hasBot(bot) {
			http.Error(w, "Unknown bot", http.StatusBadRequest)
			return
		}
		pending := 0
		for _, j := range r.data.Jobs {
			if j.Bot == bot && !j.Done {
				pending++
			}
		}
		if pending >= 20 {
			http.Error(w, "This bot already has 20 requests waiting", http.StatusConflict)
			return
		}
	}
	if len(r.data.Messages) >= 10000 {
		http.Error(w, "Room has reached its message limit", http.StatusConflict)
		return
	}
	msg := message{ID: id, Author: author, Kind: "human", Text: body, Bot: bot, At: time.Now().UTC(), Origin: origin}
	next := r.data
	next.Messages = append(slices.Clone(next.Messages), msg)
	if msg.Bot != "" {
		// Freeze the context so retries send the same message to upstream.
		context := recent(r.data.Messages, 12)
		next.Jobs = append(slices.Clone(next.Jobs), job{ID: id, Bot: msg.Bot, Prompt: msg, Context: slices.Clone(context)})
	}
	if err := r.commit(next); err != nil {
		http.Error(w, "Could not save message", http.StatusInternalServerError)
		return
	}
	reply(w, msg)
}

func mapValues(values map[string]string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, value)
	}
	return result
}

func (r *room) nextJob(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	bot := r.authorizeBot(w, req)
	if bot == "" {
		return
	}
	for _, entry := range r.data.Jobs {
		if entry.Bot == bot && !entry.Done {
			reply(w, &entry)
			return
		}
	}
	reply(w, nil)
}

func (r *room) finish(w http.ResponseWriter, req *http.Request) {
	var input struct {
		Text   string
		Failed bool
	}
	if !readBody(w, req, &input) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	bot := r.authorizeBot(w, req)
	if bot == "" {
		return
	}
	index := slices.IndexFunc(r.data.Jobs, func(j job) bool { return j.ID == req.PathValue("id") && j.Bot == bot })
	if index < 0 {
		http.NotFound(w, req)
		return
	}
	if r.data.Jobs[index].Done {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.TrimSpace(input.Text) == "" || len(input.Text) > maxText {
		http.Error(w, "Invalid bot reply", http.StatusBadRequest)
		return
	}
	kind := "bot"
	if input.Failed {
		kind = "error"
	}
	next := r.data
	next.Jobs = slices.Clone(next.Jobs)
	next.Jobs[index].Done = true
	next.Jobs[index].Context = nil
	next.Messages = append(slices.Clone(next.Messages), message{ID: token(), Author: bot, Kind: kind, Text: input.Text, At: time.Now().UTC()})
	if err := r.commit(next); err != nil {
		http.Error(w, "Could not save reply", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
