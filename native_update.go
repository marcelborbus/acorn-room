package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type nativeService struct {
	Manager string
	ID      string
	System  bool
}

type nativeUpdateState struct {
	Target, OriginalHash, InstalledHash, Acorn string
	Mode                                       uint32
	Service                                    nativeService
	Configs                                    []string
}

func nativeUpdate(ctx context.Context, args []string) error {
	if len(args) == 0 || (args[0] != "apply" && args[0] != "undo" && args[0] != "status") {
		return errors.New("usage: acorn-room native apply | undo | status (add -h for options)")
	}
	action := args[0]
	configDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(configDir, "acorn-room")
	flags := flag.NewFlagSet("native "+action, flag.ContinueOnError)
	recordPath := flags.String("state", filepath.Join(dir, "native-update.json"), "private update state file")
	original := flags.String("original", "", "adopt a previously installed extension using the saved original executable")
	replacement := flags.String("replacement", "", "locally built patched Acorn executable")
	acorn := flags.String("acorn", "http://127.0.0.1:7777", "health-check URL for this Acorn server")
	unit := flags.String("unit", "acorn.service", "Linux systemd service name")
	system := flags.Bool("system", false, "manage a Linux system service")
	plist := flags.String("launch-agent", "", "macOS LaunchAgent plist path")
	var configs []string
	flags.Func("bridge-config", "private native connector config, repeat for each group", func(path string) error {
		configs = append(configs, path)
		return nil
	})
	if err := flags.Parse(args[1:]); err != nil {
		return flagResult(err)
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	statePath, err := filepath.Abs(*recordPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(statePath+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("another Acorn update is using this state: %w", err)
	}

	var state nativeUpdateState
	err = loadJSON(statePath, &state)
	if errors.Is(err, os.ErrNotExist) {
		if action == "status" {
			logUpdate("No Acorn Room update has been recorded.")
			return nil
		}
		if action == "undo" {
			return errors.New("no recorded update to undo")
		}
		state, err = prepareNativeUpdate(ctx, statePath, *replacement, *original, *acorn, *unit, *system, *plist)
	}
	if err != nil {
		return err
	}
	if action == "status" {
		return reportNativeUpdate(state)
	}
	if len(configs) == 0 && len(state.Configs) == 0 {
		path := filepath.Join(dir, "native.json")
		if _, err := os.Stat(path); err == nil {
			configs = []string{path}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, path := range configs {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		var connector nativeConfig
		if err := loadJSON(absolute, &connector); err != nil {
			return err
		}
		if connector.Acorn != state.Acorn {
			return fmt.Errorf("connector at %s is configured for a different Acorn server", absolute)
		}
		if !containsPath(state.Configs, absolute) {
			state.Configs = append(state.Configs, absolute)
		}
	}
	if err := saveJSON(statePath, state); err != nil {
		return err
	}
	if action == "undo" {
		return undoNativeUpdate(ctx, statePath, state)
	}
	if *replacement == "" {
		return errors.New("apply needs --replacement pointing to the patched Acorn executable")
	}
	return applyNativeUpdate(ctx, statePath, &state, *replacement)
}

func containsPath(paths []string, path string) bool {
	for _, existing := range paths {
		if existing == path {
			return true
		}
	}
	return false
}

func logUpdate(text string) { fmt.Fprintln(os.Stdout, text) }

func prepareNativeUpdate(ctx context.Context, path, candidate, adopt, base, unit string, system bool, plist string) (nativeUpdateState, error) {
	var state nativeUpdateState
	if candidate == "" {
		return state, errors.New("apply needs --replacement pointing to the patched Acorn executable")
	}
	base, err := endpoint(base)
	if err != nil {
		return state, err
	}
	manager, target, err := discoverNativeService(ctx, unit, system, plist)
	if err != nil {
		return state, err
	}
	if err := checkAcornVersion(ctx, target); err != nil {
		return state, err
	}
	if err := checkAcornVersion(ctx, candidate); err != nil {
		return state, err
	}
	if err := awaitNativeHealth(ctx, base, adopt != "", 5*time.Second); err != nil {
		return state, fmt.Errorf("the original Acorn server is not healthy: %w", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return state, err
	}
	current, err := executableHash(target)
	if err != nil {
		return state, err
	}
	patched, err := executableHash(candidate)
	if err != nil {
		return state, err
	}
	if adopt == "" && current == patched {
		return state, errors.New("the running executable already matches the replacement and no original backup is recorded")
	}
	originalPath, originalHash, installedHash := target, current, ""
	if adopt != "" {
		if err := checkAcornVersion(ctx, adopt); err != nil {
			return state, err
		}
		originalPath = adopt
		originalHash, err = executableHash(adopt)
		if err != nil {
			return state, err
		}
		if originalHash == current {
			return state, errors.New("the supplied original is identical to the already patched executable")
		}
		installedHash = current
	}
	if backupHash, err := executableHash(path + ".original"); err == nil {
		if backupHash != originalHash {
			return state, errors.New("an existing original backup differs from the original executable")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return state, err
	} else if err := copyExecutable(originalPath, path+".original", 0700); err != nil {
		return state, fmt.Errorf("save prior Acorn executable: %w", err)
	}
	state = nativeUpdateState{Target: target, Mode: uint32(info.Mode().Perm()), OriginalHash: originalHash,
		InstalledHash: installedHash, Acorn: base, Service: manager}
	if err := newJSON(path, state); err != nil {
		return state, err
	}
	return state, nil
}

func reportNativeUpdate(state nativeUpdateState) error {
	current, err := executableHash(state.Target)
	if err != nil {
		return err
	}
	switch current {
	case state.OriginalHash:
		logUpdate("The original Acorn executable is installed.")
	case state.InstalledHash:
		logUpdate("The Acorn Room extension executable is installed.")
	default:
		return errors.New("Acorn was replaced outside this updater")
	}
	return nil
}

func applyNativeUpdate(ctx context.Context, path string, state *nativeUpdateState, candidate string) error {
	current, err := executableHash(state.Target)
	if err != nil {
		return err
	}
	if current != state.OriginalHash && current != state.InstalledHash {
		return errors.New("Acorn changed outside the updater; the existing executable was preserved")
	}
	before, err := executableHash(path + ".original")
	if err != nil || before != state.OriginalHash {
		return errors.New("the original Acorn backup is missing or has changed")
	}
	patched, err := executableHash(candidate)
	if err != nil {
		return err
	}
	if current == patched && current == state.InstalledHash {
		if err := awaitNativeHealth(ctx, state.Acorn, true, 3*time.Second); err != nil {
			if err := restartNative(ctx, *state, true); err != nil {
				return err
			}
		}
		return setNativeGroupsActive(ctx, state.Configs, true)
	}
	if patched == state.OriginalHash {
		return errors.New("the replacement matches the original executable")
	}
	if err := checkAcornVersion(ctx, candidate); err != nil {
		return err
	}
	previouslyPatched := current == state.InstalledHash
	fallback := path + ".original"
	if previouslyPatched {
		fallback = path + ".previous"
		if err := copyExecutable(state.Target, fallback, 0700); err != nil {
			return err
		}
	}
	previous := state.InstalledHash
	state.InstalledHash = patched
	if err := saveJSON(path, state); err != nil {
		return err
	}
	if err := copyExecutable(candidate, state.Target, os.FileMode(state.Mode)); err != nil {
		state.InstalledHash = previous
		return errors.Join(err, saveJSON(path, state))
	}
	if err := restartNative(ctx, *state, true); err != nil {
		recovery := context.WithoutCancel(ctx)
		if restoreErr := copyExecutable(fallback, state.Target, os.FileMode(state.Mode)); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restore previous executable: %w", restoreErr))
		}
		state.InstalledHash = previous
		if restoreErr := restartNative(recovery, *state, previouslyPatched); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restart previous executable: %w", restoreErr), saveJSON(path, state))
		}
		return errors.Join(fmt.Errorf("Acorn Room update failed its health check; the previous server was restored: %w", err),
			saveJSON(path, state))
	}
	if err := setNativeGroupsActive(ctx, state.Configs, true); err != nil {
		return err
	}
	logUpdate("Acorn Room extension active. The original executable is available for undo.")
	return nil
}

func undoNativeUpdate(ctx context.Context, path string, state nativeUpdateState) error {
	before, err := executableHash(path + ".original")
	if err != nil || before != state.OriginalHash {
		return errors.New("the original Acorn backup is missing or has changed")
	}
	current, err := executableHash(state.Target)
	if err != nil {
		return err
	}
	if current == state.OriginalHash {
		if err := awaitNativeHealth(ctx, state.Acorn, false, 3*time.Second); err != nil {
			return restartNative(ctx, state, false)
		}
		return nil
	}
	if current != state.InstalledHash {
		return errors.New("Acorn changed outside the updater; the existing executable was preserved")
	}
	if err := setNativeGroupsActive(ctx, state.Configs, false); err != nil {
		_ = setNativeGroupsActive(context.WithoutCancel(ctx), state.Configs, true)
		return fmt.Errorf("archive native room groups: %w", err)
	}
	backup := path + ".patched"
	if err := copyExecutable(state.Target, backup, 0700); err != nil {
		_ = setNativeGroupsActive(context.WithoutCancel(ctx), state.Configs, true)
		return err
	}
	if err := copyExecutable(path+".original", state.Target, os.FileMode(state.Mode)); err != nil {
		_ = setNativeGroupsActive(context.WithoutCancel(ctx), state.Configs, true)
		return err
	}
	if err := restartNative(ctx, state, false); err != nil {
		recovery := context.WithoutCancel(ctx)
		if restoreErr := copyExecutable(backup, state.Target, os.FileMode(state.Mode)); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		if restoreErr := restartNative(recovery, state, true); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		return errors.Join(fmt.Errorf("undo failed; the working extension was restored: %w", err),
			setNativeGroupsActive(recovery, state.Configs, true))
	}
	logUpdate("Original Acorn server restored. Archived room groups remain available for reactivation.")
	return nil
}

func setNativeGroupsActive(ctx context.Context, paths []string, active bool) error {
	for _, path := range paths {
		var config nativeConfig
		if err := loadJSON(path, &config); err != nil {
			return err
		}
		base, err := endpoint(config.Acorn)
		if err != nil || config.GroupID == "" || config.AcornToken == "" {
			return errors.New("invalid native connector configuration")
		}
		acorn := service{base, config.AcornToken}
		if err := acorn.call(ctx, "POST", "/api/acorn-room/"+url.PathEscape(config.GroupID)+"/activation",
			map[string]bool{"active": active}, nil); err != nil {
			return err
		}
	}
	return nil
}

func checkAcornVersion(ctx context.Context, path string) error {
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return fmt.Errorf("check Acorn executable version: %w", err)
	}
	version := strings.TrimSpace(string(out))
	if version != "acorn 0.4.4" && version != "acorn 0.4.4-dev" {
		return errors.New("this package supports Acorn 0.4.4; choose a matching server build")
	}
	return nil
}

func executableHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("expected a regular executable file")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func copyExecutable(source, target string, mode os.FileMode) error {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".acorn-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, src)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(tmp.Name(), target)
}

var acornServiceUnit = regexp.MustCompile(`^[a-zA-Z0-9._@-]+\.service$`)

func discoverNativeService(ctx context.Context, unit string, system bool, plist string) (nativeService, string, error) {
	var manager nativeService
	var executable string
	switch runtime.GOOS {
	case "linux":
		if !acornServiceUnit.MatchString(unit) || strings.HasPrefix(unit, "-") {
			return manager, "", errors.New("invalid Acorn systemd service name")
		}
		manager = nativeService{Manager: "systemd", ID: unit, System: system}
		out, err := manager.run(ctx, "show", "--property=MainPID", "--value")
		if err != nil {
			return manager, "", err
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil || pid <= 0 {
			return manager, "", errors.New("the selected Acorn service is not running")
		}
		executable, err = os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
		if err != nil {
			return manager, "", err
		}
		// Avoid replacing the executable behind a launcher wrapper or a transient executable.
		start, err := manager.run(ctx, "show", "--property=ExecStart", "--value")
		if err != nil || !strings.Contains(string(start), "path="+executable+" ;") {
			return manager, "", errors.New("the selected unit does not start the running Acorn executable directly")
		}
	case "darwin":
		if system || os.Geteuid() == 0 {
			return manager, "", errors.New("manage the macOS Acorn LaunchAgent as its signed-in owner")
		}
		if plist == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return manager, "", err
			}
			plist = filepath.Join(home, "Library", "LaunchAgents", "app.acorn.server.plist")
		}
		out, err := exec.CommandContext(ctx, "plutil", "-convert", "json", "-o", "-", plist).Output()
		if err != nil {
			return manager, "", fmt.Errorf("read Acorn LaunchAgent: %w", err)
		}
		var launch struct {
			Label, Program   string
			ProgramArguments []string
		}
		if err := json.Unmarshal(out, &launch); err != nil || launch.Label == "" || len(launch.ProgramArguments) < 2 || launch.ProgramArguments[1] != "serve" {
			return manager, "", errors.New("the LaunchAgent does not directly run Acorn serve")
		}
		executable = launch.Program
		if executable == "" {
			executable = launch.ProgramArguments[0]
		}
		manager = nativeService{Manager: "launchd", ID: "gui/" + strconv.Itoa(os.Getuid()) + "/" + launch.Label}
		if _, err := manager.run(ctx, "print"); err != nil {
			return manager, "", err
		}
	default:
		return manager, "", errors.New("native updates support Linux systemd and macOS LaunchAgents")
	}
	if !filepath.IsAbs(executable) || strings.Contains(executable, ".app"+string(os.PathSeparator)) {
		return manager, "", errors.New("use a stand-alone Acorn server executable")
	}
	target, err := filepath.EvalSymlinks(executable)
	if err == nil && strings.Contains(target, ".app"+string(os.PathSeparator)) {
		return manager, "", errors.New("use a stand-alone Acorn server executable")
	}
	return manager, target, err
}

func (s nativeService) run(ctx context.Context, args ...string) ([]byte, error) {
	var cmd *exec.Cmd
	switch s.Manager {
	case "systemd":
		if !s.System {
			args = append([]string{"--user"}, args...)
		}
		cmd = exec.CommandContext(ctx, "systemctl", append(args, s.ID)...)
	case "launchd":
		cmd = exec.CommandContext(ctx, "launchctl", append(args, s.ID)...)
	default:
		return nil, errors.New("unsupported Acorn service manager")
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", s.Manager, s.ID, err)
	}
	return out, nil
}

func restartNative(ctx context.Context, state nativeUpdateState, patched bool) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	args := []string{"restart"}
	if state.Service.Manager == "launchd" {
		args = []string{"kickstart", "-k"}
	}
	if _, err := state.Service.run(ctx, args...); err != nil {
		return err
	}
	return awaitNativeHealth(ctx, state.Acorn, patched, 25*time.Second)
}

func awaitNativeHealth(ctx context.Context, base string, patched bool, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	acorn := service{base: base}
	for {
		if err := acorn.call(ctx, "GET", "/api/info", nil, nil); err == nil {
			var capability struct{ Version int }
			err := acorn.call(ctx, "GET", "/api/acorn-room", nil, &capability)
			var status statusError
			if (patched && err == nil && capability.Version == 1) ||
				(!patched && errors.As(err, &status) && status.code == http.StatusNotFound) {
				return nil
			}
		}
		if !tick(ctx, 300*time.Millisecond) {
			return fmt.Errorf("Acorn health check at %s timed out", base)
		}
	}
}
