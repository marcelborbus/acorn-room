package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	log.SetFlags(0)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: acorn-room init | serve | connect | bridge | native (add -h for options)")
	}
	switch args[0] {
	case "init":
		return initialize(args[1:])
	case "serve":
		return serve(ctx, args[1:])
	case "connect":
		return connect(ctx, args[1:])
	case "bridge":
		return bridge(ctx, args[1:])
	case "native":
		return nativeUpdate(ctx, args[1:])
	default:
		return errors.New("usage: acorn-room init | serve | connect | bridge | native (add -h for options)")
	}
}

func initialize(args []string) error {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	statePath := flags.String("state", "room.json", "room state file")
	address := flags.String("url", "http://127.0.0.1:8780", "URL participants will open")
	people := flags.String("people", "Alice,Bob", "comma-separated participant names")
	bots := flags.String("bots", "cedar,maple", "comma-separated legacy room bot handles; empty for a native-only room")
	if err := flags.Parse(args); err != nil {
		return flagResult(err)
	}
	base, err := endpoint(*address)
	if err != nil {
		return err
	}
	names, err := namesList(*people, 2, 30, func(s string) bool { return len(s) <= 64 && !strings.ContainsAny(s, "\n\r\t") })
	if err != nil {
		return err
	}
	var handles []string
	if strings.TrimSpace(*bots) != "" {
		handles, err = namesList(*bots, 2, 10, handlePattern.MatchString)
		if err != nil {
			return err
		}
	}
	state := roomState{People: map[string]string{}, Bots: map[string]string{}}
	var instructions []string
	for _, name := range names {
		key := token()
		state.People[digest(key)] = name
		instructions = append(instructions, fmt.Sprintf("%s browser invite: %s/#%s", name, base, key))
	}
	for _, handle := range handles {
		key := token()
		state.Bots[digest(key)] = handle
		instructions = append(instructions, fmt.Sprintf("@%s connector key: %s", handle, key))
	}
	if err := newJSON(*statePath, state); err != nil {
		return err
	}
	log.Print("Share each invite or key privately with its owner.")
	fmt.Println(strings.Join(instructions, "\n"))
	return nil
}

func namesList(raw string, min, max int, valid func(string) bool) ([]string, error) {
	values := strings.Split(raw, ",")
	if len(values) < min || len(values) > max {
		return nil, fmt.Errorf("expected %d–%d comma-separated names", min, max)
	}
	seen := map[string]bool{}
	for i, value := range values {
		value = strings.TrimSpace(value)
		folded := strings.ToLower(value)
		if value == "" || seen[folded] || !valid(value) {
			return nil, errors.New("names must be distinct and valid")
		}
		values[i], seen[folded] = value, true
	}
	return values, nil
}

func flagResult(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func newJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := saveJSON(path, value); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func localHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func endpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" ||
		(u.Path != "" && u.Path != "/") || (u.Scheme != "https" && !(u.Scheme == "http" && localHost(u.Hostname()))) {
		return "", errors.New("use a base HTTPS URL or loopback HTTP URL, without a path")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func serve(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	statePath := flags.String("state", "room.json", "room state file")
	listen := flags.String("listen", "127.0.0.1:8780", "listen address")
	cert := flags.String("tls-cert", "", "TLS certificate (required with non-loopback listen)")
	key := flags.String("tls-key", "", "TLS key")
	if err := flags.Parse(args); err != nil {
		return flagResult(err)
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return err
	}
	if (*cert == "") != (*key == "") || (!localHost(host) && *cert == "") {
		return errors.New("a non-loopback listener requires both TLS flags (or proxy to loopback)")
	}
	r := &room{path: *statePath}
	if err := loadJSON(*statePath, &r.data); err != nil {
		return err
	}
	server := &http.Server{Addr: *listen, Handler: r.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("Room listening on %s", *listen)
	if *cert != "" {
		err = server.ListenAndServeTLS(*cert, *key)
	} else {
		err = server.ListenAndServe()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
