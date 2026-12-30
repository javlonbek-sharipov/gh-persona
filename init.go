package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type ghAccount struct {
	Login       string `json:"login"`
	Active      bool   `json:"active"`
	GitProtocol string `json:"gitProtocol"`
}

func ghAccounts() ([]ghAccount, error) {
	gh, err := realGH()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(gh, "auth", "status", "--hostname", "github.com", "--json", "hosts")
	cmd.Env = envWithout("GH_TOKEN", "GITHUB_TOKEN", "GH_HOST")
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New("no GitHub accounts found; run: gh auth login --hostname github.com")
	}
	var result struct {
		Hosts map[string][]ghAccount `json:"hosts"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return nil, fmt.Errorf("could not read gh account list: %w", err)
	}
	return result.Hosts["github.com"], nil
}

func personaNameFor(login string, c *Config) string {
	name := strings.ToLower(login)
	var b strings.Builder
	for i, r := range name {
		if r == '-' || r == '_' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	name = strings.Trim(b.String(), "-_")
	if name == "" {
		name = "personal"
	}
	base := name
	for i := 2; c.Personas[name] != nil; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

func publicSSHKeys() []string {
	matches, _ := filepath.Glob(filepath.Join(homeDir(), ".ssh", "*.pub"))
	var keys []string
	for _, path := range matches {
		b, _ := os.ReadFile(path)
		fields := strings.Fields(string(b))
		if len(fields) >= 2 && strings.HasPrefix(fields[0], "ssh-") {
			keys = append(keys, path)
		}
	}
	return keys
}

func confirm(r *bufio.Reader, out io.Writer, question string, yes bool) (bool, error) {
	fmt.Fprintf(out, "%s [Y/n] ", question)
	answer, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	if errors.Is(err, io.EOF) && strings.TrimSpace(answer) == "" {
		return false, errors.New("input is not interactive; use --yes to accept the defaults")
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer == "" {
		return yes, nil
	}
	return answer == "y" || answer == "yes", nil
}

func cmdInit(c *Config, args []string) error {
	f := newFlags("init")
	yes := f.Bool("yes", false, "")
	offline := f.Bool("offline", false, "")
	skipDoctor := f.Bool("skip-doctor", false, "")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("usage: gh persona init [--yes] [--offline] [--skip-doctor]")
	}
	accounts, err := ghAccounts()
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		return errors.New("no GitHub accounts found; run: gh auth login --hostname github.com")
	}
	r := bufio.NewReader(os.Stdin)
	ask := func(question string, def bool) (bool, error) {
		if *yes {
			return def, nil
		}
		return confirm(r, os.Stdout, question, def)
	}
	keys := publicSSHKeys()
	for _, account := range accounts {
		existing := ""
		for name, p := range c.Personas {
			if strings.EqualFold(p.User, account.Login) {
				existing = name
			}
		}
		if existing != "" {
			fmt.Printf("Account %s is already configured as %s.\n", account.Login, existing)
			continue
		}
		name := personaNameFor(account.Login, c)
		add, err := ask(fmt.Sprintf("Add GitHub account %s as persona %s?", account.Login, name), true)
		if err != nil {
			return err
		}
		if !add {
			continue
		}
		p := &Persona{User: account.Login, Email: account.Login + "@users.noreply.github.com"}
		if account.GitProtocol == "ssh" && len(keys) > 0 && !*yes {
			fmt.Printf("Public keys for %s:\n", account.Login)
			for i, key := range keys {
				fmt.Printf("  %d) %s\n", i+1, key)
			}
			fmt.Print("Choose a key for SSH and signing (0 for none): ")
			choice, err := r.ReadString('\n')
			if err != nil {
				return errors.New("could not read key choice")
			}
			var index int
			if _, err := fmt.Sscan(choice, &index); err != nil || index < 0 || index > len(keys) {
				return errors.New("invalid key choice")
			}
			if index > 0 {
				p.SSHKey = keys[index-1]
				p.SigningKey = p.SSHKey
				fmt.Printf("Using %s for SSH and commit signing.\n", p.SSHKey)
			}
		}
		c.Personas[name] = p
		fmt.Printf("Added %s (%s).\n", name, p.Email)
	}
	if len(c.Personas) == 0 {
		return errors.New("no personas configured")
	}
	if err := c.save(); err != nil {
		return err
	}
	if err := cmdInstall(nil); err != nil {
		return err
	}
	if !*skipDoctor {
		args := []string{"--offline"}
		if !*offline {
			args = nil
		}
		return cmdDoctor(c, args)
	}
	return nil
}
