package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// identityEnv provides the same identity to commands outside a repository, or
// to commands which do not read git's generated configuration. Explicitly set
// identity variables still win, just like an existing GH_TOKEN does.
func identityEnv(p *Persona) []string {
	env := os.Environ()
	name := p.GitName
	if name == "" {
		name = p.User
	}
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": name, "GIT_COMMITTER_NAME": name,
		"GIT_AUTHOR_EMAIL": p.Email, "GIT_COMMITTER_EMAIL": p.Email,
	} {
		if os.Getenv(k) == "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func gitIdentityEnv(env []string, name string, p *Persona) []string {
	n, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	set := func(key, value string) {
		env = append(env,
			"GIT_CONFIG_KEY_"+strconv.Itoa(n)+"="+key,
			"GIT_CONFIG_VALUE_"+strconv.Itoa(n)+"="+value)
		n++
	}
	gitName := p.GitName
	if gitName == "" {
		gitName = p.User
	}
	set("user.name", gitName)
	set("user.email", p.Email)
	set("user.signingKey", p.SigningKey)
	set("commit.gpgSign", strconv.FormatBool(p.SigningKey != ""))
	set("tag.gpgSign", strconv.FormatBool(p.SigningKey != ""))
	if p.SigningKey != "" {
		format := "openpgp"
		if isSSHSigningKey(p.SigningKey) {
			format = "ssh"
			set("gpg.ssh.allowedSignersFile", allowedSignersPath(name))
		}
		set("gpg.format", format)
	}
	return envSet(env, "GIT_CONFIG_COUNT", strconv.Itoa(n))
}

func cmdExec(c *Config, args []string) error {
	var name string
	var command []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			if i+1 >= len(args) {
				return errors.New("usage: gh persona exec <name> -- <command> [args...]")
			}
			command = args[i+1:]
			break
		}
		if name != "" {
			return errors.New("use -- before the command: gh persona exec <name> -- <command> [args...]")
		}
		if strings.HasPrefix(args[i], "-") {
			return fmt.Errorf("unknown exec option %q", args[i])
		}
		name = args[i]
	}
	if name == "" || len(command) == 0 {
		return errors.New("usage: gh persona exec <name> -- <command> [args...]")
	}
	p := c.Personas[name]
	if p == nil {
		return fmt.Errorf("persona %q does not exist", name)
	}
	path, err := exec.LookPath(command[0])
	if err != nil {
		return err
	}
	env := gitIdentityEnv(identityEnv(p), name, p)
	env = envSet(env, "GH_PERSONA", name)
	// A wrapper may remove an inherited GH_PERSONA. Passing GH_TOKEN here would
	// leak the account into unrelated hosts, so the gh shim resolves it normally.
	base := filepath.Base(path)
	if base != "gh" && base != "gh-persona" && os.Getenv("GIT_SSH_COMMAND") == "" && os.Getenv("GIT_SSH") == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		env = append(env, "GIT_SSH_COMMAND="+shellQuote(exe)+" ssh")
	}
	return syscall.Exec(path, command, env)
}
