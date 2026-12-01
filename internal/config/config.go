// Package config loads the Hologram API key from a config file, with
// environment variables taking precedence.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config holds the credentials and defaults used for API calls.
type Config struct {
	// APIKey is the key from Settings > API in the Hologram dashboard.
	APIKey string `toml:"api_key"`
	// OrgID is applied as the orgid query parameter on operations that take
	// one, when the call does not set it. Empty means the API's own default,
	// which is the key owner's personal organization.
	OrgID string `toml:"org_id,omitempty"`
	// Endpoint overrides the API base URL. Empty means the default.
	Endpoint string `toml:"endpoint,omitempty"`
}

// Path returns the config file location, honouring XDG_CONFIG_HOME.
func Path() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "hologramctl", "config.toml"), nil
}

// Load reads the config file if it exists, then applies environment overrides.
// A missing file is not an error as long as the environment supplies a key.
func Load() (*Config, error) {
	cfg := &Config{}

	path, err := Path()
	if err != nil {
		return nil, err
	}
	if data, err := os.ReadFile(path); err == nil {
		if err := toml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}
		warnIfWorldReadable(path)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}

	if v := os.Getenv("HOLOGRAM_API_KEY"); v != "" {
		cfg.APIKey = v
	}
	if v := os.Getenv("HOLOGRAM_ORGID"); v != "" {
		cfg.OrgID = v
	}
	if v := os.Getenv("HOLOGRAM_ENDPOINT"); v != "" {
		cfg.Endpoint = v
	}

	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.OrgID = strings.TrimSpace(cfg.OrgID)
	return cfg, nil
}

// Validate reports whether the config is usable for making API calls.
func (c *Config) Validate() error {
	if c.APIKey != "" {
		return nil
	}
	path, _ := Path()
	return fmt.Errorf("no API key configured.\n\nRun `hologramctl auth init` to write %s, or set HOLOGRAM_API_KEY.\nYour key is at https://dashboard.hologram.io/settings/api", path)
}

// Save writes the config file with owner-only permissions.
func Save(cfg *Config) (string, error) {
	path, err := Path()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}

	// O_CREATE applies its mode only when it creates the file, so rewriting a
	// config that already existed would keep whatever permissions it had.
	// Narrow them before the key is written, not after.
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return "", fmt.Errorf("securing %s: %w", path, err)
	}

	if err := toml.NewEncoder(f).Encode(cfg); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("writing %s: %w", path, err)
	}
	return path, nil
}

func warnIfWorldReadable(path string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		fmt.Fprintf(os.Stderr, "warning: %s is mode %04o; it holds an API key. Run: chmod 600 %s\n", path, mode, path)
	}
}
