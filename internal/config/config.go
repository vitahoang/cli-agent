// Package config loads and edits the TOML config file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
	}
}

// keyTypes lists the keys whose value type is not string.
var keyTypes = map[string]string{
	"allow_dangerous_modes": "bool",
	"context.enabled":       "bool",
	"context.max_lines":     "int",
	"context.max_bytes":     "int",
}

// Path returns the config file path: $CLI_AGENT_CONFIG, else
// os.UserConfigDir()/cli-agent/config.toml.
func Path(getenv func(string) string) (string, error) {
	if p := getenv("CLI_AGENT_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cli-agent", "config.toml"), nil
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
	if c.DefaultMode == nil {
		c.DefaultMode = map[string]string{}
	}
	return c, nil
}

func splitKey(key string) ([]string, error) {
	parts := strings.Split(key, ".")
	for _, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("invalid key %q", key)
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
	default:
		return fmt.Sprint(t), nil
	}
}

// Get returns the value for a dotted key, from the file or else the defaults.
// ok is false when neither has it.
func Get(path, key string) (value string, ok bool, err error) {
	parts, err := splitKey(key)
	if err != nil {
		return "", false, err
	}
	m, err := readMap(path)
	if err != nil {
		return "", false, err
	}
	v, found := lookup(m, parts)
	if !found {
		d := Defaults()
		dm := map[string]any{
			"default_backend":       d.DefaultBackend,
			"allow_dangerous_modes": d.AllowDangerousModes,
			"context": map[string]any{
				"enabled": d.Context.Enabled, "max_lines": d.Context.MaxLines, "max_bytes": d.Context.MaxBytes,
			},
		}
		if v, found = lookup(dm, parts); !found {
			return "", false, nil
		}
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

func typed(key, value string) (any, error) {
	switch keyTypes[key] {
	case "bool":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return nil, &ValueError{fmt.Sprintf("%s must be true or false, got %q", key, value)}
		}
		return b, nil
	case "int":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, &ValueError{fmt.Sprintf("%s must be an integer, got %q", key, value)}
		}
		return n, nil
	}
	return value, nil
}

// Set writes value at the dotted key, preserving every other key. Comments and
// formatting are not preserved (the file is rewritten from a generic map).
func Set(path, key, value string) error {
	parts, err := splitKey(key)
	if err != nil {
		return err
	}
	v, err := typed(key, value)
	if err != nil {
		return err
	}
	m, err := readMap(path)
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
			return fmt.Errorf("cannot set %s: %q is not a table", key, p)
		}
		cur = t
	}
	cur[parts[len(parts)-1]] = v

	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(m); err != nil {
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
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
