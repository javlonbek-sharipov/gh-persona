package main

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Match is a resolved persona and the rule that selected it.
type Match struct {
	Name string
	*Persona
	Reason string
}

// Repo describes the git repository around the current directory, if any.
type Repo struct {
	GitDir  string // empty outside a repository
	Root    string // working tree, or bare repository directory
	Pin     string
	Remotes []Remote
}

type Remote struct{ Name, URL, Owner string }

func git(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	return strings.TrimSpace(string(out)), err
}

func repoAt(dir string) Repo {
	var r Repo
	if dir == "" {
		dir, _ = os.Getwd()
	}
	gitDir, err := gitAt(dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return r
	}
	r.GitDir = gitDir
	r.Root, _ = gitAt(dir, "rev-parse", "--show-toplevel")
	if r.Root == "" {
		r.Root = gitDir
	}
	r.Pin, _ = gitAt(dir, "config", "--local", "--get", "persona.pin")
	out, _ := gitAt(dir, "config", "--get-regexp", `^remote\..*\.url$`)
	for _, line := range strings.Split(out, "\n") {
		key, u, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".url")
		r.Remotes = append(r.Remotes, Remote{name, u, ownerFromURL(u)})
	}
	return r
}

func currentRepo() Repo { return repoAt("") }

// owner is the owner of origin, or of the first GitHub remote without one.
func (r Repo) owner() string {
	first := ""
	for _, m := range r.Remotes {
		if m.Name == "origin" && m.Owner != "" {
			return m.Owner
		}
		if first == "" {
			first = m.Owner
		}
	}
	return first
}

func (r Repo) hasOwner(owner string) bool {
	for _, m := range r.Remotes {
		if owner != "" && strings.EqualFold(m.Owner, owner) {
			return true
		}
	}
	return false
}

// resolve picks the persona for owner (may be empty) in the given repository.
// Order: GH_PERSONA, pin, owner, directory, default. It never guesses.
func (c *Config) resolve(owner string, repo Repo) (*Match, error) {
	pick := func(name, reason string) (*Match, error) {
		if p := c.Personas[name]; p != nil {
			return &Match{name, p, reason}, nil
		}
		return nil, fmt.Errorf("persona %q (%s) does not exist", name, reason)
	}
	if n := os.Getenv("GH_PERSONA"); n != "" {
		return pick(n, "GH_PERSONA")
	}
	// A pin covers its own repository, not an unrelated one being cloned or
	// queried from inside it.
	if repo.Pin != "" && (owner == "" || repo.hasOwner(owner)) {
		return pick(repo.Pin, "pinned in this repository")
	}
	if owner != "" {
		for _, n := range c.names() {
			for _, o := range c.Personas[n].allOwners() {
				if strings.EqualFold(o, owner) {
					return pick(n, "owner "+owner)
				}
			}
		}
	}
	here := repo.Root
	if here == "" {
		here, _ = os.Getwd()
	}
	here = realPath(here)
	best, bestName := "", ""
	for _, n := range c.names() {
		for _, d := range c.Personas[n].Dirs {
			if within(here, d) && len(d) > len(best) {
				best, bestName = d, n
			}
		}
	}
	if best != "" {
		return pick(bestName, "directory "+best)
	}
	if c.Default != "" {
		return pick(c.Default, "default")
	}
	what := "this directory"
	if owner != "" {
		what = "GitHub owner " + owner
	}
	return nil, fmt.Errorf(`no persona matches %s
  add a rule:    gh persona edit <name> --owner <owner>   (or --dir <path>)
  this repo:     gh persona pin <name>
  just once:     GH_PERSONA=<name> <command>
  catch-all:     gh persona default <name>`, what)
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

func isGitHubHost(h string) bool {
	h = strings.ToLower(h)
	return h == "github.com" || h == "www.github.com" || h == "ssh.github.com"
}

var scpRe = regexp.MustCompile(`^(?:[^@/:]+@)?([^/:]+):(.+)$`)

// ownerFromURL returns the owner of a github.com URL, or "".
func ownerFromURL(raw string) string {
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || !isGitHubHost(u.Hostname()) {
			return ""
		}
		return ownerFromPath(u.Path)
	}
	if m := scpRe.FindStringSubmatch(raw); m != nil && isGitHubHost(m[1]) {
		return ownerFromPath(m[2])
	}
	return ""
}

// ownerFromPath returns "acme" for "acme/repo.git" and "/acme/repo".
func ownerFromPath(p string) string {
	owner, rest, ok := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	if !ok || rest == "" || !ownerRe.MatchString(owner) {
		return ""
	}
	return owner
}
