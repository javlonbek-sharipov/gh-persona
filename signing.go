package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// cmdSignTest signs and verifies a temporary commit with a persona's full
// configuration. It never touches the current repository or its Git identity.
func cmdSignTest(c *Config, args []string) error {
	if len(args) != 1 || c.Personas[args[0]] == nil {
		return errors.New("usage: gh persona sign-test <name>")
	}
	name := args[0]
	p := c.Personas[name]
	if p.SigningKey == "" {
		return fmt.Errorf("persona %q has signing disabled; enable it with: gh persona edit %s --signing-key <key>", name, name)
	}
	// Regenerating also creates the allowed-signers file for an old config.
	if err := c.writeGitConfig(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "gh-persona-sign-test-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	run := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = gitIdentityEnv(identityEnv(p), name, p)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if out, err := run("init", "-q"); err != nil {
		return fmt.Errorf("initialize signing test: %s", out)
	}
	if out, err := run("commit", "--allow-empty", "-m", "gh-persona signing test"); err != nil {
		return fmt.Errorf("could not sign a test commit: %s", out)
	}
	if _, err := run("verify-commit", "HEAD"); err != nil {
		// GPG may not have the corresponding public key imported, while Git
		// cannot import it automatically. Give an actionable diagnosis.
		out, _ := run("verify-commit", "HEAD")
		return fmt.Errorf("the commit was signed but verification failed: %s", out)
	}
	format := "OpenPGP"
	if isSSHSigningKey(p.SigningKey) {
		format = "SSH"
	}
	fmt.Printf("ok    %s: created and verified a %s-signed temporary commit.\n", name, format)
	fmt.Println("Your repository and branches were not changed.")
	return nil
}
