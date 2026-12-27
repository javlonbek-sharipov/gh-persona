// gh-persona picks the right GitHub account for every git and gh command.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const usage = `Use several GitHub accounts on one machine without switching.

Usage: gh persona <command>

Personas
  add <name> --user <login> --email <email> [options]
  edit <name> [options]       change a persona; --owner and --dir add rules
  rename <old> <new>
  remove <name>
  list
  default <name>|--unset      persona for everything no rule matches

  Options:
    --git-name <name>         commit author name (default: the login)
    --ssh-key <path>          SSH key for git over SSH
    --signing-key <key>       SSH key path or GPG key ID; "" turns signing off
    --sign                    sign with the SSH key given by --ssh-key
    --owner <owner>           user or organization it handles (repeatable)
    --dir <path>              directory it handles (repeatable)
    --remove-owner, --remove-dir

Repositories
  status                      which persona applies here, and why
  pin <name>                  always use this persona in this repository
  unpin

Setup
  install [--shim-dir <dir>]  hook into git and install the gh shim
  uninstall                   undo install; personas are kept
  doctor [--offline]          find configuration problems

Order: GH_PERSONA, pin, owner, directory, default. If nothing matches, the
command fails instead of using the wrong account.
`

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "gh-persona:", err)
	os.Exit(1)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fatal(err)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "help", "--help", "-h":
		fmt.Print(usage)
		return nil
	// Called by git and by the shim, not by people.
	case "credential":
		return runCredential(args, os.Stdin, os.Stdout)
	case "ssh":
		return runSSH(args)
	case "shim":
		return runShim(args)
	case "install":
		return cmdInstall(args)
	case "uninstall":
		return cmdUninstall()
	}

	c, err := loadConfig()
	if err != nil {
		return err
	}
	switch cmd {
	case "add", "edit":
		return cmdEdit(c, cmd == "add", args)
	case "rename":
		return cmdRename(c, args)
	case "remove":
		return cmdRemove(c, args)
	case "list":
		return cmdList(c)
	case "default":
		return cmdDefault(c, args)
	case "status":
		return cmdStatus(c)
	case "pin":
		return cmdPin(c, args)
	case "unpin":
		return cmdUnpin()
	case "doctor":
		return cmdDoctor(c, args)
	}
	return fmt.Errorf("unknown command %q; see: gh persona help", cmd)
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(s string) error { *l = append(*l, s); return nil }

func newFlags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	return f
}

func cmdEdit(c *Config, add bool, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("missing persona name")
	}
	name := args[0]
	p := c.Personas[name]
	if add && p != nil {
		return fmt.Errorf("persona %q already exists; use: gh persona edit %s", name, name)
	}
	if !add && p == nil {
		return fmt.Errorf("persona %q does not exist", name)
	}
	if add {
		p = &Persona{}
		c.Personas[name] = p
	}

	var owners, dirs, rmOwners, rmDirs listFlag
	f := newFlags("persona")
	f.StringVar(&p.User, "user", p.User, "")
	f.StringVar(&p.Email, "email", p.Email, "")
	f.StringVar(&p.GitName, "git-name", p.GitName, "")
	sshKey := f.String("ssh-key", p.SSHKey, "")
	signKey := f.String("signing-key", p.SigningKey, "")
	sign := f.Bool("sign", false, "")
	f.Var(&owners, "owner", "")
	f.Var(&dirs, "dir", "")
	f.Var(&rmOwners, "remove-owner", "")
	f.Var(&rmDirs, "remove-dir", "")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", f.Arg(0))
	}

	keyPath := func(k string) (string, error) {
		if k == "" {
			return "", nil
		}
		k, err := absPath(k)
		if err == nil && !fileExists(k) {
			err = fmt.Errorf("key %s does not exist", k)
		}
		return k, err
	}
	var err error
	if p.SSHKey, err = keyPath(*sshKey); err != nil {
		return err
	}
	if *sign {
		if p.SSHKey == "" {
			return errors.New("--sign needs --ssh-key; for GPG use --signing-key <key ID>")
		}
		*signKey = p.SSHKey
	}
	if strings.Contains(*signKey, "/") && !strings.HasPrefix(*signKey, "key::") && !strings.HasPrefix(*signKey, "ssh-") {
		if *signKey, err = keyPath(*signKey); err != nil {
			return err
		}
	}
	p.SigningKey = *signKey

	drop := func(list []string, v string) []string {
		var out []string
		for _, x := range list {
			if !strings.EqualFold(x, v) {
				out = append(out, x)
			}
		}
		return out
	}
	for _, o := range rmOwners {
		p.Owners = drop(p.Owners, o)
	}
	for _, o := range owners {
		p.Owners = append(drop(p.Owners, o), o)
	}
	for _, d := range rmDirs {
		if d, err = absPath(d); err != nil {
			return err
		}
		p.Dirs = drop(p.Dirs, realPath(d))
	}
	for _, d := range dirs {
		if d, err = absPath(d); err != nil {
			return err
		}
		if !fileExists(d) {
			return fmt.Errorf("directory %s does not exist", d)
		}
		d = realPath(d)
		p.Dirs = append(drop(p.Dirs, d), d)
	}
	if err := c.save(); err != nil {
		return err
	}
	fmt.Printf("Saved persona %s (%s, %s)\n", name, p.User, p.Email)
	if _, err := p.token(); err != nil {
		fmt.Println("Note:", err)
	}
	if !installed() {
		fmt.Println("Next: gh persona install")
	}
	return nil
}

func cmdRename(c *Config, args []string) error {
	if len(args) != 2 {
		return errors.New("usage: gh persona rename <old> <new>")
	}
	from, to := args[0], args[1]
	if c.Personas[from] == nil {
		return fmt.Errorf("persona %q does not exist", from)
	}
	if c.Personas[to] != nil {
		return fmt.Errorf("persona %q already exists", to)
	}
	c.Personas[to] = c.Personas[from]
	delete(c.Personas, from)
	if c.Default == from {
		c.Default = to
	}
	if err := c.save(); err != nil {
		return err
	}
	fmt.Printf("Renamed %s to %s. Repositories pinned to %s need: gh persona pin %s\n", from, to, from, to)
	return nil
}

func cmdRemove(c *Config, args []string) error {
	if len(args) != 1 || c.Personas[args[0]] == nil {
		return errors.New("name an existing persona; see: gh persona list")
	}
	delete(c.Personas, args[0])
	if c.Default == args[0] {
		c.Default = ""
	}
	if err := c.save(); err != nil {
		return err
	}
	fmt.Printf("Removed %s. Its gh login and SSH key were not touched.\n", args[0])
	return nil
}

func cmdList(c *Config) error {
	if len(c.Personas) == 0 {
		fmt.Println("No personas yet. Start with: gh persona add <name> --user <login> --email <email>")
	}
	for _, n := range c.names() {
		p := c.Personas[n]
		mark := ""
		if n == c.Default {
			mark = " (default)"
		}
		fmt.Printf("%s%s\n  account  %s <%s>\n  owners   %s\n", n, mark, p.User, p.Email, strings.Join(p.allOwners(), ", "))
		for _, kv := range [][2]string{{"dirs", strings.Join(p.Dirs, ", ")}, {"ssh", p.SSHKey}, {"signing", p.SigningKey}} {
			if kv[1] != "" {
				fmt.Printf("  %-8s %s\n", kv[0], kv[1])
			}
		}
	}
	return nil
}

func cmdDefault(c *Config, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: gh persona default <name>|--unset")
	}
	c.Default = args[0]
	if args[0] == "--unset" {
		c.Default = ""
	}
	return c.save()
}

func cmdPin(c *Config, args []string) error {
	if len(args) != 1 || c.Personas[args[0]] == nil {
		return errors.New("name an existing persona; see: gh persona list")
	}
	if err := cmdUnpin(); err != nil {
		return err
	}
	if _, err := git("config", "--local", "persona.pin", args[0]); err != nil {
		return err
	}
	if _, err := git("config", "--local", "--add", "include.path", personaGitConfig(args[0])); err != nil {
		return err
	}
	fmt.Printf("This repository now uses %s\n", args[0])
	return nil
}

func cmdUnpin() error {
	repo := currentRepo()
	if repo.GitDir == "" {
		return errors.New("not in a git repository")
	}
	if repo.Pin == "" {
		return nil
	}
	if _, err := git("config", "--local", "--unset-all", "persona.pin"); err != nil {
		return err
	}
	// Fails harmlessly when the include was already removed by hand.
	_, _ = git("config", "--local", "--fixed-value", "--unset-all", "include.path", personaGitConfig(repo.Pin))
	return nil
}

// identityProblem compares what git would commit with to the resolved persona.
func identityProblem(m *Match) string {
	email, _ := git("config", "user.email")
	if email == m.Email {
		return ""
	}
	if email == "" {
		email = "no email"
	}
	return fmt.Sprintf("git would commit with %s, not %s; fix with: gh persona pin %s", email, m.Email, m.Name)
}

func cmdStatus(c *Config) error {
	repo := currentRepo()
	m, err := c.resolve(repo.owner(), repo)
	if err != nil {
		return err
	}
	fmt.Printf("persona  %s (%s)\naccount  %s\n", m.Name, m.Reason, m.User)
	if repo.GitDir == "" {
		// Git applies directory rules only inside a repository, so asking it
		// here would wrongly report that there is no identity.
		fmt.Printf("commits  %s (in repositories created here)\n", m.Email)
		if !installed() {
			fmt.Println("warning: not installed yet; run: gh persona install")
		}
		return nil
	}
	email, _ := git("config", "user.email")
	fmt.Printf("commits  %s", email)
	if s, _ := git("config", "--type=bool", "commit.gpgSign"); s == "true" {
		fmt.Print(", signed")
	}
	fmt.Println()
	for _, r := range repo.Remotes {
		who := "not on github.com"
		if r.Owner != "" {
			if rm, err := c.resolve(r.Owner, repo); err == nil {
				who = rm.Name
			} else {
				who = "no persona"
			}
		}
		fmt.Printf("remote   %s -> %s\n", r.Name, who)
	}
	if !installed() {
		fmt.Println("warning: not installed yet; run: gh persona install")
	} else if s := identityProblem(m); s != "" {
		fmt.Println("warning:", s)
	}
	return nil
}

func installed() bool {
	b, _ := os.ReadFile(globalGitConfig())
	return strings.Contains(string(b), blockBegin)
}

func shimRecord() string { return filepath.Join(dataDir(), "shim-path") }

func cmdInstall(args []string) error {
	f := newFlags("install")
	dir := f.String("shim-dir", filepath.Join(dataDir(), "bin"), "")
	if err := f.Parse(args); err != nil {
		return err
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	if len(c.Personas) == 0 {
		return errors.New("add a persona first: gh persona add <name> --user <login> --email <email>")
	}
	d, err := absPath(*dir)
	if err != nil {
		return err
	}
	shim := filepath.Join(d, "gh")
	if _, err := os.Lstat(shim); err == nil && !isShim(shim) {
		return fmt.Errorf("%s exists and is not ours; choose another --shim-dir", shim)
	}
	if old, _ := git("config", "--global", "--includes", "core.sshCommand"); old != "" && !strings.Contains(old, "gh-persona") {
		fmt.Printf("Note: this overrides your core.sshCommand (%s)\n", old)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := c.save(); err != nil {
		return err
	}
	removeShim() // in case an earlier install used another directory
	script := fmt.Sprintf("#!/bin/sh\n%s: runs gh as the account that fits the repository\nbin=%s\n"+
		"[ -x \"$bin\" ] || { echo \"gh-persona is gone; delete $0 to use gh directly\" >&2; exit 1; }\n"+
		"exec \"$bin\" shim \"$@\"\n", shimMarker, shellQuote(exe))
	if err := writeFile(shim, []byte(script), 0o755); err != nil {
		return err
	}
	if err := writeFile(shimRecord(), []byte(shim), 0o600); err != nil {
		return err
	}
	path, err := setGlobalInclude(true)
	if err != nil {
		return err
	}
	fmt.Printf("Hooked into %s\nInstalled the gh shim at %s\n", path, shim)
	if !shimFirst(shim) {
		fmt.Printf("\nPut it first in PATH, at the end of ~/.zshrc or ~/.bashrc:\n  export PATH=%s:\"$PATH\"\n", shellQuote(d))
	}
	fmt.Println("\nThen check everything with: gh persona doctor")
	return nil
}

// shimFirst reports whether typing gh runs the shim.
func shimFirst(shim string) bool {
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if p := filepath.Join(d, "gh"); fileExists(p) {
			return realPath(p) == realPath(shim)
		}
	}
	return false
}

func removeShim() {
	b, err := os.ReadFile(shimRecord())
	if err != nil {
		return
	}
	if isShim(string(b)) {
		os.Remove(string(b))
	}
	os.Remove(shimRecord())
}

func cmdUninstall() error {
	path, err := setGlobalInclude(false)
	if err != nil {
		return err
	}
	removeShim()
	fmt.Printf("Removed the hook from %s and the gh shim.\nPersonas are kept in %s; pinned repositories keep their identity until unpinned.\n", path, configDir())
	return nil
}
