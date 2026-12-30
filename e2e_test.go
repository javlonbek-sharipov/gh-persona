package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gh-persona")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "gh-persona")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// The fake gh knows two accounts and otherwise reports the token it was given.
const fakeGH = `#!/bin/sh
if [ "$1 $2" = "auth token" ]; then
  case "$6" in alice|alice-work) echo "tok-$6"; exit 0;; esac
  exit 1
fi
if [ "$1 $2 $3" = "auth status --hostname" ]; then
  echo '{"hosts":{"github.com":[{"login":"alice","active":true,"gitProtocol":"ssh"},{"login":"alice-work","active":false,"gitProtocol":"https"}]}}'
  exit 0
fi
if [ "$1" = api ]; then echo "${GH_TOKEN#tok-}"; exit 0; fi
echo "gh token=$GH_TOKEN args=$*"
`

const fakeSSH = `#!/bin/sh
for a in "$@"; do [ "$a" = -G ] && exit 0; done
echo "ssh $*" >&2
exit 1
`

type box struct {
	t    *testing.T
	home string
	env  []string
}

func newBox(t *testing.T) *box {
	t.Parallel()
	home := realPath(t.TempDir())
	b := &box{t: t, home: home}
	b.env = []string{
		"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "TMPDIR=" + os.TempDir(),
		"PATH=" + home + "/.local/share/gh-persona/bin:" + home + "/fake:" + os.Getenv("PATH"),
	}
	b.write("fake/gh", fakeGH, 0o755)
	b.write("fake/ssh", fakeSSH, 0o755)
	for _, k := range []string{"alice", "work"} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", home+"/"+k).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	b.write("oss/.keep", "", 0o644)
	b.write(".gitconfig", "[alias]\n\tst = status\n", 0o644)
	b.ok(home, binary, "add", "personal", "--user", "alice", "--email", "alice@home", "--ssh-key", "~/alice", "--dir", "~/oss")
	b.ok(home, binary, "add", "work", "--user", "alice-work", "--email", "alice@acme", "--ssh-key", "~/work", "--sign", "--owner", "Acme")
	b.ok(home, binary, "install")
	return b
}

func (b *box) write(rel, s string, mode os.FileMode) {
	b.t.Helper()
	p := filepath.Join(b.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		b.t.Fatal(err)
	}
}

func (b *box) run(dir, stdin string, args ...string) (string, error) {
	path := args[0]
	if !strings.Contains(path, "/") { // look it up in the box's PATH, not ours
		args = append([]string{"/usr/bin/env"}, args...)
		path = args[0]
	}
	cmd := exec.Command(path, args[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, b.env, strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (b *box) ok(dir string, args ...string) string {
	b.t.Helper()
	out, err := b.run(dir, "", args...)
	if err != nil {
		b.t.Fatalf("%q: %v\n%s", args, err, out)
	}
	return out
}

func (b *box) repo(rel, origin string) string {
	b.t.Helper()
	dir := filepath.Join(b.home, rel)
	b.ok(b.home, "git", "init", "-q", dir)
	if origin != "" {
		b.ok(dir, "git", "remote", "add", "origin", origin)
	}
	return dir
}

func want(t *testing.T, got, sub string) {
	t.Helper()
	if !strings.Contains(got, sub) {
		t.Errorf("want %q in:\n%s", sub, got)
	}
}

func TestIdentity(t *testing.T) {
	b := newBox(t)
	for i, c := range [][2]string{
		{"https://github.com/acme/r.git", "alice@acme"}, // configured as "Acme"
		{"https://bob@github.com/ACME/r.git", "alice@acme"},
		{"git@github.com:acme/r.git", "alice@acme"},
		{"ssh://git@github.com/acme/r.git", "alice@acme"},
		{"ssh://git@ssh.github.com:443/acme/r.git", "alice@acme"},
		{"git@github.com:alice/r.git", "alice@home"},
	} {
		d := b.repo("id"+string(rune('a'+i)), c[0])
		if got := b.ok(d, "git", "config", "user.email"); got != c[1] {
			t.Errorf("%s: got %s", c[0], got)
		}
	}
	if got := b.ok(b.repo("oss/new", ""), "git", "config", "user.email"); got != "alice@home" {
		t.Errorf("directory rule: %s", got)
	}
	if got := b.ok(b.repo("oss/w", "git@github.com:acme/r.git"), "git", "config", "user.email"); got != "alice@acme" {
		t.Errorf("owner must beat directory: %s", got)
	}
	out, err := b.run(b.repo("nowhere", ""), "", "git", "commit", "--allow-empty", "-m", "x")
	if err == nil {
		t.Errorf("commit without a persona must fail: %s", out)
	}
}

func TestSigning(t *testing.T) {
	b := newBox(t)
	w := b.repo("w", "git@github.com:acme/r.git")
	b.ok(w, "git", "commit", "-q", "--allow-empty", "-m", "x")
	want(t, b.ok(w, "git", "cat-file", "commit", "HEAD"), "BEGIN SSH SIGNATURE")
	// Both personas match this fork; the pinned one must not use the other's key.
	f := b.repo("f", "git@github.com:alice/r.git")
	b.ok(f, "git", "remote", "add", "upstream", "git@github.com:acme/r.git")
	want(t, b.ok(f, binary, "status"), "warning: git would commit with alice@acme")
	b.ok(f, binary, "pin", "personal")
	b.ok(f, "git", "commit", "-q", "--allow-empty", "-m", "x")
	c := b.ok(f, "git", "cat-file", "commit", "HEAD")
	want(t, c, "alice@home")
	if strings.Contains(c, "SIGNATURE") {
		t.Error("signed with another persona's key")
	}
	b.ok(f, binary, "pin", "work")
	b.ok(f, "git", "commit", "-q", "--allow-empty", "-m", "signed")
	b.ok(f, "git", "verify-commit", "HEAD")
	b.ok(f, binary, "unpin")
	if got := b.ok(f, "git", "config", "user.email"); got != "alice@acme" {
		t.Errorf("unpin left the identity behind: %s", got)
	}
}

func TestCredential(t *testing.T) {
	b := newBox(t)
	b.write(".gitconfig", "[credential]\n\thelper = \"!f() { echo username=wrong; echo password=wrong; }; f\"\n", 0o644)
	b.ok(b.home, binary, "install")
	fill := func(dir, path string) (string, error) {
		return b.run(dir, "protocol=https\nhost=github.com\npath="+path+"\n\n", "git", "credential", "fill")
	}
	out, _ := fill(b.home, "acme/r.git")
	want(t, out, "password=tok-alice-work")
	out, _ = fill(b.home, "alice/r.git")
	want(t, out+"\n", "password=tok-alice\n")
	out, err := fill(b.home, "stranger/r.git")
	if err == nil || strings.Contains(out, "password=") {
		t.Errorf("unknown owner must fail: %s", out)
	}
	want(t, out, "no persona matches GitHub owner stranger")
	// A pin must not leak into an unrelated repository cloned from inside.
	p := b.repo("p", "https://github.com/alice/r.git")
	b.ok(p, binary, "pin", "personal")
	out, _ = fill(p, "acme/r.git")
	want(t, out, "password=tok-alice-work")
	// Other hosts keep their own helper.
	out, _ = b.run(b.home, "protocol=https\nhost=gitlab.com\n\n", "git", "credential", "fill")
	want(t, out, "username=wrong")
}

func TestSSH(t *testing.T) {
	b := newBox(t)
	out, _ := b.run(b.home, "", "git", "clone", "git@github.com:acme/r.git", "c1")
	want(t, out, "ssh -i "+b.home+"/work -o IdentitiesOnly=yes")
	out, _ = b.run(b.home, "", "git", "clone", "git@github.com:alice/r.git", "c2")
	want(t, out, "ssh -i "+b.home+"/alice ")
	out, _ = b.run(b.home, "", "git", "clone", "git@github.com:stranger/r.git", "c3")
	want(t, out, "no persona matches GitHub owner stranger")
	if strings.Contains(out, "ssh -i") {
		t.Error("ssh must not run without a persona")
	}
	out, _ = b.run(b.home, "", "git", "clone", "git@gitlab.com:acme/r.git", "c4")
	want(t, out, "ssh ")
	if strings.Contains(out, "-i ") {
		t.Errorf("other hosts must be untouched: %s", out)
	}
}

func TestShim(t *testing.T) {
	b := newBox(t)
	w := b.repo("w", "git@github.com:acme/r.git")
	want(t, b.ok(w, "gh", "pr", "list"), "gh token=tok-alice-work args=pr list")
	want(t, b.ok(w, "gh", "pr", "list", "-R", "alice/x"), "token=tok-alice args")
	want(t, b.ok(w, "gh", "auth", "status"), "token= args=auth status")
	want(t, b.ok(b.home, "env", "GH_PERSONA=work", "gh", "pr", "create", "--body", "a b"), "token=tok-alice-work args=pr create --body a b")
	want(t, b.ok(w, "env", "GH_TOKEN=mine", "gh", "pr", "list"), "token=mine ")
	out, err := b.run(b.home, "", "gh", "search", "repos", "x")
	if err == nil {
		t.Errorf("no match must fail: %s", out)
	}
	b.ok(b.home, binary, "default", "personal")
	want(t, b.ok(b.home, "gh", "search", "repos", "x"), "token=tok-alice args")
}

func TestLifecycle(t *testing.T) {
	b := newBox(t)
	read := func() string {
		s, _ := os.ReadFile(filepath.Join(b.home, ".gitconfig"))
		return string(s)
	}
	b.ok(b.home, binary, "install")
	if n := strings.Count(read(), blockBegin); n != 1 {
		t.Errorf("%d blocks after a second install", n)
	}
	want(t, b.ok(b.home, binary, "doctor", "--offline"), "gh runs through the shim")

	// What gh auth setup-git does: append its own helper after ours.
	b.write(".gitconfig", read()+"[credential \"https://github.com\"]\n\thelper = \n\thelper = !gh auth git-credential\n", 0o644)
	out, err := b.run(b.home, "", binary, "doctor", "--offline")
	if err == nil {
		t.Error("doctor missed a competing helper")
	}
	want(t, out, "another credential helper wins")
	b.ok(b.home, binary, "install")
	b.ok(b.home, binary, "doctor", "--offline")

	if out, err := b.run(b.home, "", binary, "add", "dup", "--user", "x", "--email", "x@x", "--owner", "ACME"); err == nil {
		t.Errorf("duplicate owner accepted: %s", out)
	}
	b.ok(b.home, binary, "uninstall")
	if s := read(); strings.Contains(s, "gh-persona") || !strings.Contains(s, "st = status") {
		t.Errorf("uninstall left:\n%s", s)
	}
	want(t, b.ok(b.home, "gh", "pr", "list"), "gh token= args=pr list")
}

// Keys held by an agent (1Password and others): only the public key is on disk.
func TestAgentKeys(t *testing.T) {
	b := newBox(t)
	doctor := func() string {
		out, _ := b.run(b.home, "", binary, "doctor", "--offline")
		return out
	}
	dir, err := os.MkdirTemp("/tmp", "ghp") // socket paths must be short
	if err != nil {
		t.Fatal(err)
	}
	sock := dir + "/s"
	agent := exec.Command("ssh-agent", "-D", "-a", sock)
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agent.Process.Kill(); agent.Wait(); os.RemoveAll(dir) })
	for i := 0; i < 100 && !fileExists(sock); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	b.ok(b.home, "env", "SSH_AUTH_SOCK="+sock, "ssh-add", "-q", b.home+"/work")
	b.ok(b.home, binary, "edit", "work", "--ssh-key", "~/work.pub", "--sign")
	os.Remove(b.home + "/work")

	out := doctor()
	want(t, out, "FAIL  work: "+b.home+"/work.pub is a public key and your SSH agent does not offer")
	want(t, out, "FAIL  work: git cannot reach the private key")
	b.env = append(b.env, "SSH_AUTH_SOCK="+sock)
	out = doctor()
	want(t, out, "ok    work: the SSH agent offers the key")
	want(t, out, "ok    work: the signing key is available")
	w := b.repo("w", "git@github.com:acme/r.git")
	b.ok(w, "git", "commit", "-q", "--allow-empty", "-m", "x")

	b.ok(b.home, "git", "config", "--global", "gpg.ssh.program", "/missing/signer")
	want(t, doctor(), "gpg.ssh.program /missing/signer cannot be run")
}

func TestRename(t *testing.T) {
	b := newBox(t)
	b.ok(b.home, binary, "default", "work")
	b.ok(b.home, binary, "rename", "work", "job")
	d := b.repo("r", "git@github.com:acme/r.git")
	want(t, b.ok(d, binary, "status"), "persona  job (owner acme)")
	want(t, b.ok(b.home, binary, "list"), "job (default)")
	if out, err := b.run(b.home, "", binary, "rename", "job", "personal"); err == nil {
		t.Errorf("rename overwrote a persona: %s", out)
	}
}

func TestStatusOutsideRepo(t *testing.T) {
	b := newBox(t)
	out := b.ok(filepath.Join(b.home, "oss"), binary, "status")
	want(t, out, "commits  alice@home (in repositories created here)")
	if strings.Contains(out, "warning") {
		t.Errorf("false warning outside a repository:\n%s", out)
	}
}

func TestStatusJSON(t *testing.T) {
	b := newBox(t)
	d := b.repo("json", "https://alice:secret@github.com/acme/r.git")
	var report statusReport
	out := b.ok(d, binary, "status", "--json")
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("invalid status JSON: %v\n%s", err, out)
	}
	if report.Persona != "work" || report.Commit == nil || !report.Commit.Signed || !report.Signing.Enabled {
		t.Errorf("unexpected report: %+v", report)
	}
	if len(report.Remotes) != 1 || report.Remotes[0].Persona != "work" {
		t.Errorf("unexpected remotes: %+v", report.Remotes)
	}
	if strings.Contains(out, "secret") || !strings.Contains(out, "alice@github.com") {
		t.Errorf("remote credentials not redacted: %s", out)
	}
	want(t, b.ok(d, binary, "status", "--verbose"), "signers ")
}

func TestExec(t *testing.T) {
	b := newBox(t)
	d := b.repo("exec", "git@github.com:acme/r.git")
	b.ok(d, binary, "exec", "personal", "--", "git", "commit", "-q", "--allow-empty", "-m", "personal")
	commit := b.ok(d, "git", "cat-file", "commit", "HEAD")
	want(t, commit, "alice@home")
	if strings.Contains(commit, "SIGNATURE") {
		t.Error("exec used another persona's signing key")
	}
	want(t, b.ok(b.home, binary, "exec", "work", "--", "gh", "pr", "list"), "token=tok-alice-work")
	b.ok(d, binary, "exec", "work", "--", "git", "commit", "-q", "--allow-empty", "-m", "work")
	b.ok(d, "git", "verify-commit", "HEAD")
}

func TestSignTest(t *testing.T) {
	b := newBox(t)
	d := b.repo("sign-test", "git@github.com:acme/r.git")
	out := b.ok(d, binary, "sign-test", "work")
	want(t, out, "created and verified a SSH-signed temporary commit")
	if _, err := b.run(d, "git", "rev-parse", "HEAD"); err == nil {
		t.Error("sign-test created a commit in the current repository")
	}
	if out, err := b.run(d, "", binary, "sign-test", "personal"); err == nil {
		t.Errorf("unsigned persona should fail: %s", out)
	}
}

func TestCloneAndAdopt(t *testing.T) {
	b := newBox(t)
	upstream := b.repo("upstream", "")
	b.ok(upstream, "git", "config", "user.name", "Alice")
	b.ok(upstream, "git", "config", "user.email", "alice@home")
	b.ok(upstream, "git", "commit", "-q", "--allow-empty", "-m", "initial")
	b.ok(upstream, "git", "remote", "add", "origin", "https://github.com/acme/upstream.git")
	b.ok(b.home, binary, "clone", upstream, "cloned", "--as", "work")
	cloned := filepath.Join(b.home, "cloned")
	if got := b.ok(cloned, "git", "config", "--local", "persona.pin"); got != "work" {
		t.Errorf("clone did not pin the repository: %s", got)
	}
	if got := b.ok(cloned, "git", "config", "user.email"); got != "alice@acme" {
		t.Errorf("clone did not install identity: %s", got)
	}

	b.ok(b.home, binary, "adopt", upstream, "--as", "work")
	if got := b.ok(upstream, "git", "config", "--local", "persona.pin"); got != "work" {
		t.Errorf("adopt did not pin the repository: %s", got)
	}
	if got := b.ok(upstream, "git", "config", "user.email"); got != "alice@acme" {
		t.Errorf("adopt did not install identity: %s", got)
	}

	// A local clone uses the same pin-on-success path as a GitHub clone. Run the
	// clone command's pin operation against it and verify the resulting identity.
	localClone := filepath.Join(b.home, "local-clone")
	b.ok(b.home, "git", "clone", "-q", upstream, localClone)
	b.ok(b.home, binary, "adopt", localClone, "--as", "personal")
	if got := b.ok(localClone, "git", "config", "user.email"); got != "alice@home" {
		t.Errorf("adopted clone identity: %s", got)
	}
}

func TestDoctorAll(t *testing.T) {
	b := newBox(t)
	good := b.repo("scan/good", "git@github.com:acme/r.git")
	_ = good
	bad := b.repo("scan/bad", "git@github.com:acme/r.git")
	b.ok(bad, "git", "config", "user.email", "wrong@example.com")
	out, err := b.run(b.home, "", binary, "doctor", "--all", "scan")
	if err == nil {
		t.Errorf("doctor --all missed a wrong identity: %s", out)
	}
	want(t, out, "FAIL  "+bad)
	want(t, out, "ok    "+b.home+"/scan/good")
	b.ok(bad, binary, "pin", "work")
	want(t, b.ok(b.home, binary, "doctor", "--all", "scan"), "Checked 2 repositories")
}

func TestInit(t *testing.T) {
	t.Parallel()
	home := realPath(t.TempDir())
	b := &box{t: t, home: home}
	b.env = []string{
		"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"PATH=" + home + "/.local/share/gh-persona/bin:" + home + "/fake:" + os.Getenv("PATH"),
	}
	b.write("fake/gh", fakeGH, 0o755)
	b.write("fake/ssh", fakeSSH, 0o755)
	b.write(".gitconfig", "[init]\n\tdefaultBranch = main\n", 0o644)
	out := b.ok(home, binary, "init", "--yes", "--offline")
	want(t, out, "Added alice (alice@users.noreply.github.com)")
	want(t, out, "Added alice-work")
	want(t, b.ok(home, binary, "list"), "alice-work")
}
