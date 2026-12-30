# gh-persona

Use several GitHub accounts on one machine without switching between them.

Set your accounts up once. After that plain `git` and `gh` use the right account
for each repository: API token, HTTPS credentials, SSH key, commit email and
signing key.

```console
$ cd ~/code/acme-api && gh pr create     # as alice-work
$ cd ~/code/dotfiles && git push         # as alice
```

`gh auth switch` changes the account for the whole machine, so terminals,
editors and agents get in each other's way. gh-persona never switches. It
decides per command.

## Install

Needs macOS or Linux, git 2.36+ and gh 2.40+.

```sh
gh extension install javlonbek-sharipov/gh-persona

gh auth login    # once per account; answer "No" to "Authenticate Git with your GitHub credentials?"
```

For guided setup, which discovers your gh accounts, offers your public SSH keys
for authentication and signing, installs the hooks, and runs diagnostics:

```sh
gh persona init
# or, for a non-interactive setup with safe defaults:
gh persona init --yes --offline
```

`init` uses `<login>@users.noreply.github.com` for new commit identities. Change
that with `gh persona edit <name> --email <email>` if you use another email.

To configure each persona explicitly instead:

```sh
gh persona add personal --user alice --email alice@example.com \
  --ssh-key ~/.ssh/personal --sign
gh persona add work --user alice-work --email alice@acme.com \
  --ssh-key ~/.ssh/work --sign --owner acme --dir ~/code/acme

gh persona install    # follow the PATH hint it prints
gh persona doctor
```

`--ssh-key` is only needed for SSH remotes, `--sign` only for signed commits. To
sign with GPG, use `--signing-key <key ID>`. For SSH, add each public key to its
GitHub account; for "Verified" commits add it a second time as a *signing* key.

### Keys in 1Password

Turn on the 1Password SSH agent and give gh-persona the **public** key. The
private key never leaves 1Password.

```sh
export SSH_AUTH_SOCK="$HOME/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
ssh-add -L                                        # keys the agent offers
ssh-add -L | grep 'my key name' > ~/.ssh/work.pub
gh persona edit work --ssh-key ~/.ssh/work.pub --sign
```

For SSH signing, gh-persona also generates a per-persona allowed-signers file,
so `git verify-commit HEAD` can verify signatures locally. Add the same public
key as a *signing* key on GitHub to get the "Verified" badge.

Check the complete signing setup without changing your repository or branches:

```sh
gh persona sign-test work
```

This creates and verifies a temporary signed commit, then deletes it. It works
with SSH and GPG signing keys.

`ssh` finds the agent through `IdentityAgent` in `~/.ssh/config`. Git ignores
that file when it signs, so signed commits also need:

```sh
git config --global gpg.ssh.program /Applications/1Password.app/Contents/MacOS/op-ssh-sign
```

That setting is global, so keep every SSH signing key in 1Password. If a key is
missing from `ssh-add -L`, add its vault to `~/.config/1Password/ssh/agent.toml`:

```toml
[[ssh-keys]]
vault = "Work"
```

The paths are for macOS. On Linux they are `~/.1password/agent.sock` and
`/opt/1Password/op-ssh-sign`.

## How an account is chosen

The first match wins:

1. `GH_PERSONA=<name>` in the environment (tokens and SSH keys only, not the commit email)
2. `gh persona pin <name>` in the repository
3. The repository owner: the account itself, or an `--owner`
4. The directory: the deepest matching `--dir`
5. `gh persona default <name>`, if you set one

If nothing matches, the command fails and says how to fix it. `gh persona
status` shows the choice for the current repository and the reason.

For scripts and editor integrations, `gh persona status --json` returns the
selected persona, effective commit identity, signing setup, remotes, and
warnings. `status --verbose` shows the same details for people.

## Everyday commands

Clone and pin in one step, or adopt an existing repository:

```sh
gh persona clone acme/api                  # choose by owner or other rules
gh persona clone --as work acme/api        # explicit override
gh persona adopt --as work ~/code/acme/api # pin an existing repository
```

The shorthand `acme/api` is cloned over HTTPS; full GitHub HTTPS and SSH URLs
are supported too. A successful clone is automatically pinned to the selected
persona. A failed clone is not pinned.

Run a single command with the complete identity of a persona, without changing
your repository pin or global configuration:

```sh
gh persona exec personal -- git commit -m "Personal contribution"
gh persona exec work -- gh pr create
```

`exec` sets authentication, commit author and committer identity, and signing
configuration for that process. Unlike `GH_PERSONA=<name>` by itself, it also
sets the commit email. It overrides an inherited `GH_PERSONA`; an explicitly
set `GH_TOKEN` still wins in `gh`.

Check every repository below a directory:

```sh
gh persona doctor --all ~/code
```

This reports unresolved repositories, conflicting remotes, and wrong commit
identities without changing them. A nonzero exit status means at least one
repository needs attention.

## What it changes

- **`~/.gitconfig`** gets one marked block that includes a generated file. That
  file sets the commit identity by remote URL and directory, a credential helper
  for `https://github.com`, `core.sshCommand`, and `user.useConfigOnly`, so git
  refuses to commit when it does not know who you are.
- **A `gh` shim** in `~/.local/share/gh-persona/bin` runs the real `gh` with
  `GH_TOKEN` set for that one command. It has to come first in `PATH`.

Tokens stay in gh's own credential store. gh-persona saves only logins, emails,
paths and rules, in `~/.config/gh-persona`.

## Good to know

- **Forks.** Git picks the commit identity if *any* remote matches. If `origin`
  and `upstream` belong to different personas, pin the repository. `status` and
  `doctor` warn about it.
- **`gh auth login` and `gh auth setup-git`** can install gh's own credential
  helper over this one. `doctor` detects that; `gh persona install` repairs it.
- **`GH_TOKEN`**, if already set, always wins in `gh`.
- **Signing.** Once one persona signs, commits by personas without a signing key
  are explicitly unsigned, even if your global config enables signing.
- **Not covered:** GitHub Enterprise and gists over git. Other hosts keep your
  existing setup.

## Uninstall

```sh
gh persona uninstall          # first: git still points at the extension
gh extension remove persona
```

## Development

```sh
go test ./...    # real git, fake gh and ssh, throwaway HOME
```

MIT licensed.
