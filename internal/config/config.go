// Package config loads and edits the TOML config file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is the typed view of the known keys. Unknown keys are ignored here
// but preserved on Set.
type Config struct {
	DefaultBackend      string            `toml:"default_backend"`
	DefaultMode         map[string]string `toml:"default_mode"`
	AllowDangerousModes bool              `toml:"allow_dangerous_modes"`
	Context             Context           `toml:"context"`
	Daemon              Daemon            `toml:"daemon"`
	Backends            Backends          `toml:"backends"`
	Render              Render            `toml:"render"`
	Session             Session           `toml:"session"`
}

// Conversation scopes (session.scope).
const (
	ScopeMain   = "main"   // one conversation per backend, shared by every shell (ADR 5)
	ScopeFolder = "folder" // one conversation per (folder, backend), the M1 rule
)

// Session configures how conversations are scoped.
type Session struct {
	Scope string `toml:"scope"` // ScopeMain or ScopeFolder
	// TabEnv: in the main session, run each tab's commands with that tab's
	// environment (a Bash hook rewrites the commands). false: no hook.
	TabEnv bool `toml:"tab_env"`
}

// Render configures output rendering.
type Render struct {
	// ColdCacheNote is the prompt-cache write size, in tokens, above which a
	// TTY reply is followed by a "cold cache" note. 0 turns the note off.
	ColdCacheNote int `toml:"cold_cache_note"`
	// Notify: when a background turn that ends detached from its tab sends a
	// terminal notification (OSC 9): NotifyAuto (known terminals only),
	// NotifyOn or NotifyOff.
	Notify string `toml:"notify"`
}

// Values of render.notify.
const (
	NotifyAuto = "auto"
	NotifyOn   = "on"
	NotifyOff  = "off"
)

const notifyChoices = `"auto", "on" or "off"`

func validNotify(s string) bool { return s == NotifyAuto || s == NotifyOn || s == NotifyOff }

// Daemon configures the warm-session daemon.
type Daemon struct {
	IdleMinutes int `toml:"idle_minutes"`
}

// Backends holds per-backend settings.
type Backends struct {
	Claude Claude `toml:"claude"`
}

// Claude holds the Claude backend's settings.
type Claude struct {
	MCP   bool   `toml:"mcp"`   // load MCP servers (false adds --strict-mcp-config)
	Model string `toml:"model"` // empty means the CLI default
}

// Context controls terminal-context capture.
type Context struct {
	Enabled  bool `toml:"enabled"`
	MaxLines int  `toml:"max_lines"`
	MaxBytes int  `toml:"max_bytes"`
}

// Defaults returns the built-in configuration.
func Defaults() Config {
	return Config{
		DefaultBackend: "claude",
		DefaultMode:    map[string]string{},
		Context:        Context{Enabled: true, MaxLines: 50, MaxBytes: 8192},
		Daemon:         Daemon{IdleMinutes: 10},
		Backends:       Backends{Claude: Claude{MCP: true}},
		Render:         Render{ColdCacheNote: 2000, Notify: NotifyAuto},
		Session:        Session{Scope: ScopeMain, TabEnv: true},
	}
}

// Path returns the config file path: $CLI_AGENT_CONFIG, else
// $XDG_CONFIG_HOME/cli-agent/config.toml, else ~/.config/cli-agent/config.toml
// (Linux and macOS); on Windows %APPDATA%\cli-agent\config.toml. The
// environment is read only through getenv.
func Path(getenv func(string) string) (string, error) {
	return pathFor(runtime.GOOS, getenv)
}

func pathFor(goos string, getenv func(string) string) (string, error) {
	if p := getenv("CLI_AGENT_CONFIG"); p != "" {
		return p, nil
	}
	if goos == "windows" {
		appdata := getenv("APPDATA")
		if appdata == "" {
			return "", errors.New("cannot locate config: %APPDATA% is not set (set CLI_AGENT_CONFIG)")
		}
		return filepath.Join(appdata, "cli-agent", "config.toml"), nil
	}
	if x := getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "cli-agent", "config.toml"), nil
	}
	home := getenv("HOME")
	if home == "" {
		return "", errors.New("cannot locate config: neither XDG_CONFIG_HOME nor HOME is set (set CLI_AGENT_CONFIG)")
	}
	return filepath.Join(home, ".config", "cli-agent", "config.toml"), nil
}

// defaultsMap is Defaults() as a generic map, the single source of truth for
// Get and for the types of known keys.
func defaultsMap() map[string]any {
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(Defaults()); err != nil {
		panic(err) // Defaults() is a fixed, encodable value
	}
	m := map[string]any{}
	if _, err := toml.Decode(b.String(), &m); err != nil {
		panic(err)
	}
	return m
}

// merge overlays over onto base (tables recursively) and returns base.
func merge(base, over map[string]any) map[string]any {
	for k, v := range over {
		if ot, ok := v.(map[string]any); ok {
			if bt, ok := base[k].(map[string]any); ok {
				base[k] = merge(bt, ot)
				continue
			}
		}
		base[k] = v
	}
	return base
}

// readMap reads the file as a generic map; a missing file yields an empty map.
func readMap(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if _, err := toml.Decode(string(data), &m); err != nil {
		return nil, parseErr(path, err)
	}
	return m, nil
}

func parseErr(path string, err error) error {
	var pe toml.ParseError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s: line %d: %s", path, pe.Position.Line, pe.Message)
	}
	return fmt.Errorf("%s: %w", path, err)
}

// Load reads the config at path over the defaults. A missing file means defaults.
func Load(path string) (Config, error) {
	c := Defaults()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if _, err := toml.Decode(string(data), &c); err != nil {
		return Defaults(), parseErr(path, err)
	}
	if err := c.validate(path); err != nil {
		return Defaults(), err
	}
	if c.DefaultMode == nil {
		c.DefaultMode = map[string]string{}
	}
	return c, nil
}

func (c Config) validate(path string) error {
	if c.Context.MaxLines < 1 {
		return fmt.Errorf("%s: context.max_lines must be at least 1, got %d", path, c.Context.MaxLines)
	}
	if c.Context.MaxBytes < 1 {
		return fmt.Errorf("%s: context.max_bytes must be at least 1, got %d", path, c.Context.MaxBytes)
	}
	if c.Daemon.IdleMinutes < 1 {
		return fmt.Errorf("%s: daemon.idle_minutes must be at least 1, got %d", path, c.Daemon.IdleMinutes)
	}
	if c.Render.ColdCacheNote < 0 {
		return fmt.Errorf("%s: render.cold_cache_note must be at least 0, got %d", path, c.Render.ColdCacheNote)
	}
	if !validNotify(c.Render.Notify) {
		return fmt.Errorf("%s: render.notify must be %s, got %q", path, notifyChoices, c.Render.Notify)
	}
	if !validScope(c.Session.Scope) {
		return fmt.Errorf("%s: session.scope must be %s, got %q", path, scopeChoices, c.Session.Scope)
	}
	return nil
}

const scopeChoices = `"main" or "folder"`

func validScope(s string) bool { return s == ScopeMain || s == ScopeFolder }

func splitKey(key string) ([]string, error) {
	parts := strings.Split(key, ".")
	for _, p := range parts {
		if p == "" {
			return nil, &ValueError{fmt.Sprintf("invalid key %q", key)}
		}
	}
	return parts, nil
}

func lookup(m map[string]any, parts []string) (any, bool) {
	var cur any = m
	for _, p := range parts {
		t, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = t[p]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func format(v any) (string, error) {
	switch t := v.(type) {
	case string:
		return t, nil
	case map[string]any:
		var b bytes.Buffer
		if err := toml.NewEncoder(&b).Encode(t); err != nil {
			return "", err
		}
		return strings.TrimRight(b.String(), "\n"), nil
	case []any, []map[string]any:
		// Encode under a throwaway key to get TOML syntax, then strip the key.
		var b bytes.Buffer
		if err := toml.NewEncoder(&b).Encode(map[string]any{"v": t}); err != nil {
			return "", err
		}
		return strings.TrimPrefix(strings.TrimRight(b.String(), "\n"), "v = "), nil
	default:
		return fmt.Sprint(t), nil
	}
}

// Get returns the value for a dotted key, from the file merged over the
// defaults. ok is false when neither has it.
func Get(path, key string) (value string, ok bool, err error) {
	parts, err := splitKey(key)
	if err != nil {
		return "", false, err
	}
	m, err := readMap(path)
	if err != nil {
		return "", false, err
	}
	v, found := lookup(merge(defaultsMap(), m), parts)
	if !found {
		return "", false, nil
	}
	s, err := format(v)
	return s, err == nil, err
}

// ValueError reports a value that does not fit its key's type.
type ValueError struct{ msg string }

func (e *ValueError) Error() string { return e.msg }

// IsValueError reports whether err is (or wraps) a ValueError.
func IsValueError(err error) bool {
	var ve *ValueError
	return errors.As(err, &ve)
}

// typed converts value to the type of the key: taken from the defaults, else
// from the existing value in the file, else string.
func typed(key string, parts []string, value string, file map[string]any) (any, error) {
	ref, ok := lookup(defaultsMap(), parts)
	if !ok {
		ref, _ = lookup(file, parts)
	}
	switch ref.(type) {
	case map[string]any:
		return nil, &ValueError{fmt.Sprintf("%s is a table; set one of its keys (e.g. %s.<name>)", key, key)}
	case bool:
		switch value {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		return nil, &ValueError{fmt.Sprintf("%s must be true or false, got %q", key, value)}
	case int64:
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, &ValueError{fmt.Sprintf("%s must be an integer, got %q", key, value)}
		}
		if n < 1 && (key == "context.max_lines" || key == "context.max_bytes" || key == "daemon.idle_minutes") {
			return nil, &ValueError{fmt.Sprintf("%s must be at least 1, got %q", key, value)}
		}
		if n < 0 && key == "render.cold_cache_note" {
			return nil, &ValueError{fmt.Sprintf("%s must be at least 0, got %q", key, value)}
		}
		return n, nil
	}
	if key == "render.notify" && !validNotify(value) {
		return nil, &ValueError{fmt.Sprintf("render.notify must be %s, got %q", notifyChoices, value)}
	}
	if key == "session.scope" && !validScope(value) {
		return nil, &ValueError{fmt.Sprintf("session.scope must be %s, got %q", scopeChoices, value)}
	}
	return value, nil
}

// Set writes value at the dotted key, preserving every other key. Comments and
// formatting are not preserved (the file is rewritten from a generic map). It
// never writes a file that Load would reject.
func Set(path, key, value string) error {
	parts, err := splitKey(key)
	if err != nil {
		return err
	}
	m, err := readMap(path)
	if err != nil {
		return err
	}
	v, err := typed(key, parts, value, m)
	if err != nil {
		return err
	}
	cur := m
	for _, p := range parts[:len(parts)-1] {
		next, ok := cur[p]
		if !ok {
			t := map[string]any{}
			cur[p] = t
			cur = t
			continue
		}
		t, ok := next.(map[string]any)
		if !ok {
			return &ValueError{fmt.Sprintf("cannot set %s: %q is not a table", key, p)}
		}
		cur = t
	}
	cur[parts[len(parts)-1]] = v

	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(m); err != nil {
		return err
	}
	probe := Defaults()
	if _, err := toml.Decode(b.String(), &probe); err != nil {
		return &ValueError{fmt.Sprintf("cannot set %s to %q: result would be an invalid config (%v)", key, value, err)}
	}
	return writeAtomic(path, b.Bytes())
}

// writeAtomic replaces the file through a temp file in the same directory. A
// symlinked path is resolved so the link survives; an existing file's mode is
// kept (new files get 0600).
func writeAtomic(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
