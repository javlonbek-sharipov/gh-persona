package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var sshHiRe = regexp.MustCompile(`Hi ([^!/]+)[!/]`)

func cmdDoctor(c *Config, args []string) error {
	f := newFlags("doctor")
	offline := f.Bool("offline", false, "")
	all := f.Bool("all", false, "")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 1 || f.NArg() == 1 && !*all {
		return errors.New("usage: gh persona doctor [--offline] [--all [directory]]")
	}
	if *all {
		root := "."
		if f.NArg() == 1 {
			root = f.Arg(0)
		}
		dir, err := absPath(root)
		if err != nil {
			return err
		}
		return doctorAll(c, dir)
	}
	bad := 0
	ok := func(format string, a ...any) { fmt.Printf("ok    "+format+"\n", a...) }
	fail := func(format string, a ...any) { bad++; fmt.Printf("FAIL  "+format+"\n", a...) }
	warn := func(format string, a ...any) { fmt.Printf("warn  "+format+"\n", a...) }

	if len(c.Personas) == 0 {
		return errors.New("no personas yet")
	}
	if !installed() {
		fail("not installed; run: gh persona install")
	} else {
		// `gh auth login` and `gh auth setup-git` append their own helper.
		helpers, _ := git("config", "--get-urlmatch", "credential.helper", "https://github.com")
		if strings.HasSuffix(helpers, " credential") && strings.Contains(helpers, "gh-persona") {
			ok("git asks gh-persona for HTTPS credentials")
		} else {
			fail("another credential helper wins for github.com (%s); run: gh persona install", helpers)
		}
		cmd, _ := git("config", "core.sshCommand")
		switch {
		case os.Getenv("GIT_SSH_COMMAND") != "" || os.Getenv("GIT_SSH") != "":
			fail("GIT_SSH_COMMAND or GIT_SSH is set and bypasses gh-persona")
		case strings.Contains(cmd, "gh-persona"):
			ok("git uses gh-persona for SSH")
		default:
			fail("core.sshCommand is %q; run: gh persona install", cmd)
		}
	}
	shim, _ := os.ReadFile(shimRecord())
	if len(shim) > 0 && shimFirst(string(shim)) {
		ok("gh runs through the shim")
	} else {
		fail("gh does not run through the shim; put its directory first in PATH (see: gh persona install)")
	}
	if os.Getenv("GH_TOKEN") != "" || os.Getenv("GITHUB_TOKEN") != "" {
		warn("GH_TOKEN or GITHUB_TOKEN is set, so gh always uses that token")
	}

	for _, n := range c.names() {
		p := c.Personas[n]
		if t, err := p.token(); err != nil {
			fail("%s: %v", n, err)
		} else if *offline {
			ok("%s: gh is logged in as %s", n, p.User)
		} else if login, err := loginOf(t); err != nil {
			fail("%s: GitHub did not accept the token: %v", n, err)
		} else if !strings.EqualFold(login, p.User) {
			fail("%s: the token belongs to %s, not %s", n, login, p.User)
		} else {
			ok("%s: the token belongs to %s", n, login)
		}
		if p.SSHKey != "" {
			checkSSH(n, p, *offline, ok, fail, warn)
		}
		if strings.HasPrefix(p.SigningKey, "/") {
			checkSigning(n, p.SigningKey, ok, fail)
		}
	}

	if repo := currentRepo(); repo.GitDir != "" {
		if m, err := c.resolve(repo.owner(), repo); err != nil {
			warn("this repository: %s", strings.SplitN(err.Error(), "\n", 2)[0])
		} else if s := identityProblem(m); s != "" {
			fail("this repository: %s", s)
		} else {
			ok("this repository uses %s (%s)", m.Name, m.Reason)
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d problem(s) found", bad)
	}
	return nil
}

func doctorAll(c *Config, root string) error {
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return fmt.Errorf("scan root %s is not a directory", root)
	}
	var repos []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable directories are not repository diagnostics
		}
		if !d.IsDir() || path == root {
			return nil
		}
		name := d.Name()
		if name == "node_modules" || name == "vendor" || name == ".cache" || strings.HasPrefix(name, ".") && name != ".git" {
			return filepath.SkipDir
		}
		if name != ".git" {
			return nil
		}
		repos = append(repos, filepath.Dir(path))
		return filepath.SkipDir
	})
	if err != nil {
		return err
	}
	sort.Strings(repos)
	if len(repos) == 0 {
		fmt.Printf("No repositories found under %s.\n", root)
		return nil
	}
	bad := 0
	for _, path := range repos {
		repo := repoAt(path)
		if repo.GitDir == "" {
			continue
		}
		m, err := c.resolve(repo.owner(), repo)
		if err != nil {
			bad++
			fmt.Printf("FAIL  %s: %s\n", path, strings.SplitN(err.Error(), "\n", 2)[0])
			continue
		}
		email, _ := gitAt(path, "config", "user.email")
		var warnings []string
		for _, remote := range repo.Remotes {
			if remote.Owner == "" {
				continue
			}
			if rm, err := c.resolve(remote.Owner, repo); err == nil && rm.Name != m.Name {
				warnings = append(warnings, fmt.Sprintf("remote %s belongs to %s", remote.Name, rm.Name))
			}
		}
		if s := identityProblemForEmail(email, m); s != "" {
			bad++
			fmt.Printf("FAIL  %s: %s (%s)\n", path, s, m.Name)
		} else {
			fmt.Printf("ok    %s: %s (%s)\n", path, m.Name, m.Reason)
		}
		for _, warning := range warnings {
			fmt.Printf("warn  %s: %s\n", path, warning)
		}
	}
	fmt.Printf("Checked %d repositories under %s.\n", len(repos), root)
	if bad > 0 {
		return fmt.Errorf("%d repository problem(s) found", bad)
	}
	return nil
}

func loginOf(token string) (string, error) {
	gh, err := realGH()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(gh, "api", "--hostname", "github.com", "user", "--jq", ".login")
	cmd.Env = append(envWithout("GH_TOKEN", "GITHUB_TOKEN"), "GH_TOKEN="+token)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

var identityAgentRe = regexp.MustCompile(`(?m)^identityagent (.+)$`)

// opSSHSign is the signing program that ships with 1Password.
var opSSHSign = func() string {
	for _, p := range []string{
		"/Applications/1Password.app/Contents/MacOS/op-ssh-sign",
		"/opt/1Password/op-ssh-sign",
	} {
		if fileExists(p) {
			return p
		}
	}
	return ""
}()

// publicOnly reports whether key is a public key with no private key beside it.
func publicOnly(key string) bool {
	return strings.HasSuffix(key, ".pub") && !fileExists(strings.TrimSuffix(key, ".pub"))
}

// agentHas reports whether the agent at sock holds the private half of pub.
func agentHas(sock, pub string) bool {
	b, err := os.ReadFile(pub)
	fields := strings.Fields(string(b))
	if err != nil || len(fields) < 2 {
		return false
	}
	cmd := exec.Command("ssh-add", "-L")
	cmd.Env = append(envWithout("SSH_AUTH_SOCK"), "SSH_AUTH_SOCK="+sock)
	out, _ := cmd.Output()
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[1] == fields[1] {
			return true
		}
	}
	return false
}

func vaultHint(sock string) string {
	if strings.Contains(strings.ToLower(sock), "1password") {
		return "; enable the key's vault in ~/.config/1Password/ssh/agent.toml"
	}
	return ""
}

// checkSigning covers what git does not say clearly: it signs through
// SSH_AUTH_SOCK or gpg.ssh.program and never reads ~/.ssh/config.
func checkSigning(n, key string, ok, fail func(string, ...any)) {
	program, _ := git("config", "--type=path", "gpg.ssh.program")
	switch {
	case !fileExists(key):
		fail("%s: signing key %s does not exist", n, key)
	case program != "":
		if _, err := exec.LookPath(program); err != nil {
			fail("%s: gpg.ssh.program %s cannot be run", n, program)
		} else {
			ok("%s: commits are signed by %s", n, program)
		}
	case !publicOnly(key) || agentHas(os.Getenv("SSH_AUTH_SOCK"), key):
		ok("%s: the signing key is available", n)
	default:
		hint := "load it into the agent at SSH_AUTH_SOCK"
		if opSSHSign != "" {
			hint = "if it is in 1Password, run: git config --global gpg.ssh.program " + opSSHSign
		}
		fail("%s: git cannot reach the private key for %s; %s", n, key, hint)
	}
}

func checkSSH(n string, p *Persona, offline bool, ok, fail, warn func(string, ...any)) {
	if !fileExists(p.SSHKey) {
		fail("%s: SSH key %s does not exist", n, p.SSHKey)
		return
	}
	// ssh falls back to keys from ~/.ssh/config, which may be another account.
	out, _ := exec.Command("ssh", append(sshArgs(p.SSHKey), "-G", "git@github.com")...).Output()
	if strings.Count("\n"+string(out), "\nidentityfile ") > 1 {
		warn("%s: ~/.ssh/config adds another IdentityFile for github.com; remove it, or ssh may fall back to it", n)
	}
	if publicOnly(p.SSHKey) {
		sock := os.Getenv("SSH_AUTH_SOCK")
		// IdentityAgent in ~/.ssh/config beats SSH_AUTH_SOCK, but only for ssh.
		if m := identityAgentRe.FindStringSubmatch(string(out)); m != nil && m[1] != "SSH_AUTH_SOCK" {
			sock = m[1]
		}
		if !agentHas(sock, p.SSHKey) {
			fail("%s: %s is a public key and your SSH agent does not offer its private key%s", n, p.SSHKey, vaultHint(sock))
			return
		}
		ok("%s: the SSH agent offers the key", n)
	}
	if offline {
		return
	}
	// GitHub greets with the login and exits 1, so only the text matters.
	args := append(sshArgs(p.SSHKey), "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "git@github.com")
	hi, _ := exec.Command("ssh", args...).CombinedOutput()
	m := sshHiRe.FindStringSubmatch(string(hi))
	switch {
	case strings.Contains(string(hi), "Host key verification failed"):
		fail("%s: ssh does not know github.com's host key yet; run: ssh -T git@github.com, and compare the fingerprint with GitHub's docs", n)
	case m == nil:
		fail("%s: SSH login failed: %s", n, strings.TrimSpace(string(hi)))
	case !strings.EqualFold(m[1], p.User):
		fail("%s: the SSH key belongs to %s, not %s", n, m[1], p.User)
	default:
		ok("%s: the SSH key belongs to %s", n, m[1])
	}
}
