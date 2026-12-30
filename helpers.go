package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const shimMarker = "# gh-persona shim"

func isShim(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 256)
	n, _ := io.ReadFull(f, buf)
	return bytes.Contains(buf[:n], []byte(shimMarker))
}

// realGH finds the gh executable behind the shim.
func realGH() (string, error) {
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		p := filepath.Join(d, "gh")
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 && !isShim(p) {
			return p, nil
		}
	}
	if p := os.Getenv("GH_PATH"); p != "" && fileExists(p) && !isShim(p) {
		return p, nil
	}
	return "", errors.New("cannot find the real gh in PATH")
}

func envWithout(keys ...string) []string {
	return envRemove(os.Environ(), keys...)
}

func envRemove(env []string, keys ...string) []string {
	var out []string
next:
	for _, kv := range env {
		for _, k := range keys {
			if strings.HasPrefix(kv, k+"=") {
				continue next
			}
		}
		out = append(out, kv)
	}
	return out
}

// envSet replaces a variable instead of appending a duplicate: on Unix, an
// inherited duplicate may take precedence over the value we intend to set.
func envSet(env []string, key, value string) []string {
	return append(envRemove(env, key), key+"="+value)
}

func (p *Persona) token() (string, error) {
	gh, err := realGH()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(gh, "auth", "token", "--hostname", "github.com", "--user", p.User)
	cmd.Env = envWithout("GH_TOKEN", "GITHUB_TOKEN", "GH_HOST")
	out, err := cmd.Output()
	t := strings.TrimSpace(string(out))
	if err != nil || t == "" {
		return "", fmt.Errorf("gh is not logged in as %s; run: gh auth login --hostname github.com", p.User)
	}
	return t, nil
}

// runCredential implements the git credential helper protocol.
func runCredential(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 1 || args[0] != "get" {
		return nil // store/erase: gh owns the tokens
	}
	req := map[string]string{}
	sc := bufio.NewScanner(in)
	for sc.Scan() && sc.Text() != "" {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			req[k] = v
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if req["protocol"] != "https" || !strings.EqualFold(req["host"], "github.com") {
		return nil
	}
	user, token, err := credentialFor(req)
	if err != nil {
		// quit stops git from prompting or asking another helper.
		fmt.Fprintln(out, "quit=1")
		return err
	}
	fmt.Fprintf(out, "username=%s\npassword=%s\n", user, token)
	return nil
}

func credentialFor(req map[string]string) (string, string, error) {
	c, err := loadConfig()
	if err != nil {
		return "", "", err
	}
	var p *Persona
	// https://alice@github.com/... names the account explicitly.
	for _, n := range c.names() {
		if req["username"] != "" && strings.EqualFold(c.Personas[n].User, req["username"]) {
			p = c.Personas[n]
		}
	}
	if p == nil {
		m, err := c.resolve(ownerFromPath(req["path"]), currentRepo())
		if err != nil {
			return "", "", err
		}
		p = m.Persona
	}
	t, err := p.token()
	return p.User, t, err
}

// parseSSH extracts the host and the repository owner from ssh arguments.
func parseSSH(args []string) (host, owner string) {
	const withValue = "BbcDEeFIiJLlmOopPQRSWw"
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-") && len(args[i]) > 1; i++ {
		if args[i] == "--" {
			i++
			break
		}
		// "-p 22" takes the next argument, "-p22" does not.
		for j, f := range args[i][1:] {
			if strings.ContainsRune(withValue, f) {
				if j == len(args[i])-2 {
					i++
				}
				break
			}
		}
	}
	if i >= len(args) {
		return "", ""
	}
	host = args[i]
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	_, path, _ := strings.Cut(strings.Join(args[i+1:], " "), " ")
	return host, ownerFromPath(strings.Trim(path, "'"))
}

func sshArgs(key string) []string {
	return []string{
		"-i", key, "-o", "IdentitiesOnly=yes",
		// A shared connection would be authenticated as whoever opened it.
		"-o", "ControlMaster=no", "-o", "ControlPath=none",
	}
}

// runSSH is core.sshCommand: plain ssh, plus the right key for github.com.
func runSSH(args []string) error {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	host, owner := parseSSH(args)
	if !isGitHubHost(host) {
		return syscall.Exec(ssh, append([]string{"ssh"}, args...), os.Environ())
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	m, err := c.resolve(owner, currentRepo())
	if err != nil {
		return err
	}
	if m.SSHKey == "" {
		return fmt.Errorf("persona %q has no SSH key; run: gh persona edit %s --ssh-key <path>", m.Name, m.Name)
	}
	if !fileExists(m.SSHKey) {
		return fmt.Errorf("persona %q: SSH key %s does not exist", m.Name, m.SSHKey)
	}
	return syscall.Exec(ssh, append(append([]string{"ssh"}, sshArgs(m.SSHKey)...), args...), os.Environ())
}

// ghTarget works out which owner a gh command is about. handled is false when
// the command should reach gh untouched.
func ghTarget(args []string, repo Repo) (owner string, handled bool) {
	if len(args) == 0 {
		return "", false
	}
	switch args[0] {
	case "auth", "config", "extension", "extensions", "ext", "alias", "completion",
		"help", "version", "persona", "--version", "--help", "-h":
		return "", false
	}
	if h := os.Getenv("GH_HOST"); h != "" && !isGitHubHost(h) {
		return "", false
	}

	repoArg, ownerArg, urlOwner := "", "", ""
	var pos []string
	for i := 0; i < len(args) && args[i] != "--"; i++ {
		a := args[i]
		next := ""
		if i+1 < len(args) {
			next = args[i+1]
		}
		switch {
		case a == "--help" || a == "-h" && len(args) <= 3:
			return "", false
		case a == "-R" || a == "--repo":
			repoArg = next
			i++
		case strings.HasPrefix(a, "--repo="):
			repoArg = a[len("--repo="):]
		case strings.HasPrefix(a, "-R"):
			repoArg = strings.TrimPrefix(a[2:], "=")
		case a == "--owner" || a == "--org":
			ownerArg = next
			i++
		case strings.HasPrefix(a, "--owner="):
			ownerArg = a[len("--owner="):]
		case strings.HasPrefix(a, "--org="):
			ownerArg = a[len("--org="):]
		case a == "--hostname":
			if !isGitHubHost(next) {
				return "", false
			}
			i++
		case strings.HasPrefix(a, "--hostname="):
			if !isGitHubHost(a[len("--hostname="):]) {
				return "", false
			}
		case strings.HasPrefix(a, "-"):
		default:
			// A value after a flag may be free text (--body https://...).
			if i > 0 && strings.HasPrefix(args[i-1], "-") && !strings.Contains(args[i-1], "=") {
				continue
			}
			pos = append(pos, a)
			if urlOwner == "" && strings.HasPrefix(a, "https://") {
				urlOwner = ownerFromURL(a)
			}
		}
	}

	if repoArg == "" {
		repoArg = os.Getenv("GH_REPO")
	}
	if repoArg == "" && urlOwner == "" && len(pos) >= 3 && pos[0] == "repo" {
		repoArg = pos[2]
	}
	if repoArg != "" {
		if strings.Contains(repoArg, ":") {
			if o := ownerFromURL(repoArg); o != "" {
				return o, true
			}
			return "", false // a repository on some other host
		}
		parts := strings.Split(repoArg, "/")
		if len(parts) == 3 {
			if !isGitHubHost(parts[0]) {
				return "", false
			}
			parts = parts[1:]
		}
		if len(parts) == 2 {
			return parts[0], true
		}
	}
	if ownerRe.MatchString(ownerArg) {
		return ownerArg, true
	}
	if urlOwner != "" {
		return urlOwner, true
	}
	if len(pos) >= 2 && pos[0] == "api" {
		p := strings.Split(strings.TrimPrefix(pos[1], "/"), "/")
		if len(p) >= 2 && (p[0] == "repos" || p[0] == "orgs") {
			o, _, _ := strings.Cut(p[1], "?")
			if ownerRe.MatchString(o) {
				return o, true
			}
		}
	}
	return repo.owner(), true
}

// runShim stands in for gh and hands it the token of the matching persona.
func runShim(args []string) error {
	gh, err := realGH()
	if err != nil {
		return err
	}
	argv := append([]string{"gh"}, args...)
	// A token that is already set is an explicit choice (or our own, when gh
	// starts an extension that calls gh again).
	if os.Getenv("GH_TOKEN") != "" || os.Getenv("GITHUB_TOKEN") != "" {
		return syscall.Exec(gh, argv, os.Environ())
	}
	repo := currentRepo()
	owner, handled := ghTarget(args, repo)
	if !handled {
		return syscall.Exec(gh, argv, os.Environ())
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	m, err := c.resolve(owner, repo)
	if err != nil {
		return err
	}
	t, err := m.token()
	if err != nil {
		return err
	}
	return syscall.Exec(gh, argv, append(os.Environ(), "GH_TOKEN="+t))
}
