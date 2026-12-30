package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
)

type commitStatus struct {
	Name            string `json:"name"`
	Email           string `json:"email"`
	Signed          bool   `json:"signed"`
	IdentityMatches bool   `json:"identityMatches"`
}

type signingStatus struct {
	Enabled            bool   `json:"enabled"`
	Format             string `json:"format,omitempty"`
	Key                string `json:"key,omitempty"`
	AllowedSignersFile string `json:"allowedSignersFile,omitempty"`
}

type remoteStatus struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Owner   string `json:"owner,omitempty"`
	Persona string `json:"persona,omitempty"`
	Error   string `json:"error,omitempty"`
}

func redactRemote(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = url.User(u.User.Username())
	return u.String()
}

type statusReport struct {
	Persona      string         `json:"persona"`
	User         string         `json:"user"`
	GitName      string         `json:"gitName"`
	Email        string         `json:"email"`
	Reason       string         `json:"reason"`
	Installed    bool           `json:"installed"`
	InRepository bool           `json:"inRepository"`
	Pin          string         `json:"pin,omitempty"`
	SSHKey       string         `json:"sshKey,omitempty"`
	Signing      signingStatus  `json:"signing"`
	Commit       *commitStatus  `json:"commit,omitempty"`
	Remotes      []remoteStatus `json:"remotes"`
	Warnings     []string       `json:"warnings"`
}

func gitAt(dir string, args ...string) (string, error) {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	return git(args...)
}

func commitStatusAt(dir string, m *Match) *commitStatus {
	name, _ := gitAt(dir, "config", "user.name")
	email, _ := gitAt(dir, "config", "user.email")
	signed, _ := gitAt(dir, "config", "--type=bool", "commit.gpgSign")
	return &commitStatus{
		Name: name, Email: email, Signed: signed == "true",
		IdentityMatches: email == m.Email,
	}
}

func makeStatus(c *Config) (*statusReport, error) {
	repo := currentRepo()
	m, err := c.resolve(repo.owner(), repo)
	if err != nil {
		return nil, err
	}
	name := m.GitName
	if name == "" {
		name = m.User
	}
	r := &statusReport{
		Persona: m.Name, User: m.User, GitName: name, Email: m.Email,
		Reason: m.Reason, Installed: installed(), InRepository: repo.GitDir != "",
		Pin: repo.Pin, SSHKey: m.SSHKey, Remotes: []remoteStatus{}, Warnings: []string{},
	}
	if m.SigningKey != "" {
		r.Signing.Enabled = true
		r.Signing.Key = m.SigningKey
		r.Signing.Format = "openpgp"
		if isSSHSigningKey(m.SigningKey) {
			r.Signing.Format = "ssh"
			r.Signing.AllowedSignersFile = allowedSignersPath(m.Name)
		}
	}
	if repo.GitDir != "" {
		r.Commit = commitStatusAt("", m)
		if s := identityProblem(m); r.Installed && s != "" {
			r.Warnings = append(r.Warnings, s)
		}
	}
	for _, remote := range repo.Remotes {
		rs := remoteStatus{Name: remote.Name, URL: redactRemote(remote.URL), Owner: remote.Owner}
		if remote.Owner == "" {
			rs.Error = "not on github.com"
		} else if rm, err := c.resolve(remote.Owner, repo); err != nil {
			rs.Error = "no persona"
		} else {
			rs.Persona = rm.Name
		}
		r.Remotes = append(r.Remotes, rs)
	}
	if !r.Installed {
		r.Warnings = append(r.Warnings, "not installed yet; run: gh persona install")
	}
	return r, nil
}

func cmdStatus(c *Config, args []string) error {
	f := newFlags("status")
	jsonOut := f.Bool("json", false, "")
	verbose := f.Bool("verbose", false, "")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("status takes no arguments")
	}
	r, err := makeStatus(c)
	if err != nil {
		return err
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	fmt.Printf("persona  %s (%s)\naccount  %s\n", r.Persona, r.Reason, r.User)
	if *verbose {
		fmt.Printf("git name %s\nemail    %s\n", r.GitName, r.Email)
		if r.SSHKey != "" {
			fmt.Printf("ssh key  %s\n", r.SSHKey)
		}
		if r.Signing.Enabled {
			fmt.Printf("signing  %s key %s\n", r.Signing.Format, r.Signing.Key)
			if r.Signing.AllowedSignersFile != "" {
				fmt.Printf("signers  %s\n", r.Signing.AllowedSignersFile)
			}
		}
	}
	if r.Commit == nil {
		fmt.Printf("commits  %s (in repositories created here)\n", r.Email)
	} else {
		fmt.Printf("commits  %s", r.Commit.Email)
		if r.Commit.Signed {
			fmt.Print(", signed")
		}
		fmt.Println()
	}
	for _, remote := range r.Remotes {
		who := remote.Persona
		if who == "" {
			who = remote.Error
		}
		fmt.Printf("remote   %s -> %s\n", remote.Name, who)
		if *verbose {
			fmt.Printf("         %s\n", remote.URL)
		}
	}
	for _, warning := range r.Warnings {
		fmt.Println("warning:", warning)
	}
	return nil
}

// identityProblem compares what git would commit with to the resolved persona.
func identityProblem(m *Match) string {
	email, _ := git("config", "user.email")
	return identityProblemForEmail(email, m)
}

func identityProblemForEmail(email string, m *Match) string {
	if email == m.Email {
		return ""
	}
	if email == "" {
		email = "no email"
	}
	return fmt.Sprintf("git would commit with %s, not %s; fix with: gh persona pin %s", email, m.Email, m.Name)
}
