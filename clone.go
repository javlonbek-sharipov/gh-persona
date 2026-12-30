package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func parsePersonaArgs(args []string, maxPos int) (name string, positional []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--as":
			if i+1 == len(args) {
				return "", nil, errors.New("--as needs a persona name")
			}
			i++
			name = args[i]
		case strings.HasPrefix(a, "--as="):
			name = strings.TrimPrefix(a, "--as=")
		case strings.HasPrefix(a, "-"):
			return "", nil, fmt.Errorf("unknown option %q", a)
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) > maxPos {
		return "", nil, errors.New("wrong number of arguments")
	}
	return name, positional, nil
}

func cmdClone(c *Config, args []string) error {
	name, positional, err := parsePersonaArgs(args, 2)
	if err != nil {
		return errors.New("usage: gh persona clone [--as <name>] <repository> [directory]")
	}
	if len(positional) == 0 {
		return errors.New("usage: gh persona clone [--as <name>] <repository> [directory]")
	}
	source := positional[0]
	owner := ownerFromURL(source)
	if owner == "" {
		if st, err := os.Stat(source); err == nil && st.IsDir() {
			if repo := repoAt(source); repo.GitDir != "" {
				owner = repo.owner()
			}
		}
	}
	if owner == "" && !strings.Contains(source, "/") {
		return fmt.Errorf("repository must be owner/repo or a GitHub URL")
	}
	if owner == "" && !strings.Contains(source, ":") {
		parts := strings.Split(strings.Trim(source, "/"), "/")
		if len(parts) == 2 && ownerRe.MatchString(parts[0]) {
			owner = parts[0]
			source = "https://github.com/" + source
		}
	}
	if owner == "" {
		return fmt.Errorf("clone supports github.com repositories; use git clone for other hosts")
	}
	var m *Match
	if name != "" {
		p := c.Personas[name]
		if p == nil {
			return fmt.Errorf("persona %q does not exist", name)
		}
		m = &Match{Name: name, Persona: p, Reason: "--as"}
	} else if m, err = c.resolve(owner, currentRepo()); err != nil {
		return err
	}
	argv := append([]string{"clone", source}, positional[1:]...)
	cmd := exec.Command("git", argv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = envSet(identityEnv(m.Persona), "GH_PERSONA", m.Name)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone as %s: %w", m.Name, err)
	}
	dir := filepath.Base(strings.TrimSuffix(source, "/"))
	if len(positional) == 2 {
		dir = positional[1]
	} else {
		dir = strings.TrimSuffix(dir, ".git")
	}
	if err := pinRepoAt(m.Name, dir); err != nil {
		return fmt.Errorf("cloned successfully, but could not pin the repository: %w", err)
	}
	fmt.Printf("Cloned as %s and pinned this repository.\n", m.Name)
	return nil
}

func cmdAdopt(c *Config, args []string) error {
	name, positional, err := parsePersonaArgs(args, 1)
	if err != nil {
		return errors.New("usage: gh persona adopt [--as <name>] [directory]")
	}
	target := "."
	if len(positional) == 1 {
		target = positional[0]
	}
	dir, err := absPath(target)
	if err != nil {
		return err
	}
	repo := repoAt(dir)
	if repo.GitDir == "" {
		return fmt.Errorf("%s is not in a git repository", dir)
	}
	var m *Match
	if name != "" {
		p := c.Personas[name]
		if p == nil {
			return fmt.Errorf("persona %q does not exist", name)
		}
		m = &Match{Name: name, Persona: p, Reason: "--as"}
	} else if m, err = c.resolve(repo.owner(), repo); err != nil {
		return err
	}
	if err := pinRepoAt(m.Name, dir); err != nil {
		return err
	}
	fmt.Printf("Adopted %s as %s (%s, %s).\n", dir, m.Name, m.User, m.Email)
	if s := identityProblemForEmail(func() string { e, _ := gitAt(dir, "config", "user.email"); return e }(), m); s != "" {
		fmt.Println("warning:", s)
	}
	return nil
}
