package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Persona is one GitHub account plus the git identity that belongs to it.
// Tokens are never stored here; they stay in gh's own credential store.
type Persona struct {
	User       string   `json:"user"`
	Email      string   `json:"email"`
	GitName    string   `json:"gitName,omitempty"`
	SSHKey     string   `json:"sshKey,omitempty"`
	SigningKey string   `json:"signingKey,omitempty"` // SSH key path or GPG key ID
	Owners     []string `json:"owners,omitempty"`
	Dirs       []string `json:"dirs,omitempty"`
}

type Config struct {
	Default  string              `json:"default,omitempty"`
	Personas map[string]*Persona `json:"personas"`
}

var (
	nameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	ownerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
)

func xdgDir(env string, fallback ...string) string {
	if d := os.Getenv(env); filepath.IsAbs(d) {
		return filepath.Join(d, "gh-persona")
	}
	return filepath.Join(append(append([]string{homeDir()}, fallback...), "gh-persona")...)
}

func configDir() string { return xdgDir("XDG_CONFIG_HOME", ".config") }
func dataDir() string   { return xdgDir("XDG_DATA_HOME", ".local", "share") }

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		fatal(err)
	}
	return h
}

func loadConfig() (*Config, error) {
	c := &Config{Personas: map[string]*Persona{}}
	path := filepath.Join(configDir(), "config.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Personas == nil {
		c.Personas = map[string]*Persona{}
	}
	return c, c.validate()
}

// save validates, writes config.json and regenerates the git config files.
func (c *Config) save() error {
	if err := c.validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(configDir(), "config.json"), append(b, '\n'), 0o600); err != nil {
		return err
	}
	return c.writeGitConfig()
}

func (c *Config) names() []string {
	var n []string
	for k := range c.Personas {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// allOwners includes the login itself: your own repositories need no rule.
func (p *Persona) allOwners() []string {
	out := []string{p.User}
	for _, o := range p.Owners {
		if !strings.EqualFold(o, p.User) {
			out = append(out, o)
		}
	}
	return out
}

func (c *Config) validate() error {
	owners, dirs := map[string]string{}, map[string]string{}
	for _, name := range c.names() {
		p := c.Personas[name]
		if !nameRe.MatchString(name) {
			return fmt.Errorf("invalid persona name %q: use letters, digits, - and _", name)
		}
		if p == nil || p.User == "" || p.Email == "" {
			return fmt.Errorf("persona %q needs both a user and an email", name)
		}
		for _, v := range []string{p.Email, p.GitName, p.SSHKey, p.SigningKey} {
			if strings.ContainsAny(v, "\n\r\x00") {
				return fmt.Errorf("persona %q: values must not contain line breaks", name)
			}
		}
		for _, o := range p.allOwners() {
			if !ownerRe.MatchString(o) {
				return fmt.Errorf("persona %q: invalid GitHub owner %q", name, o)
			}
			k := strings.ToLower(o)
			if other, dup := owners[k]; dup {
				return fmt.Errorf("owner %q belongs to both %q and %q", o, other, name)
			}
			owners[k] = name
		}
		for _, d := range p.Dirs {
			if !filepath.IsAbs(d) || strings.ContainsAny(d, "\n\r\x00") {
				return fmt.Errorf("persona %q: invalid directory %q", name, d)
			}
			if other, dup := dirs[d]; dup {
				return fmt.Errorf("directory %q belongs to both %q and %q", d, other, name)
			}
			dirs[d] = name
		}
	}
	if c.Default != "" && c.Personas[c.Default] == nil {
		return fmt.Errorf("default persona %q does not exist", c.Default)
	}
	return nil
}

// absPath expands ~ and makes a path absolute.
func absPath(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = filepath.Join(homeDir(), p[1:])
	}
	return filepath.Abs(p)
}

// realPath resolves symlinks when it can, so /var and /private/var compare equal.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// writeFile replaces path atomically, following symlinks (dotfile managers).
func writeFile(path string, data []byte, mode os.FileMode) error {
	path = realPath(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".gh-persona-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Chmod(mode), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
