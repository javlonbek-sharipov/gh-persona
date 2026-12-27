package main

import "testing"

func TestOwnerFromURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/acme/r.git":           "acme",
		"https://bob@github.com/acme/r":           "acme",
		"git@github.com:acme/r.git":               "acme",
		"github.com:acme/r.git":                   "acme",
		"ssh://git@github.com/acme/r.git":         "acme",
		"ssh://git@ssh.github.com:443/acme/r.git": "acme",
		"https://github.com.evil.io/acme/r":       "",
		"https://gitlab.com/acme/r":               "",
		"git@gitlab.com:acme/r.git":               "",
		"/srv/acme/r":                             "",
		"https://github.com/acme":                 "",
	} {
		if got := ownerFromURL(in); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

func TestParseSSH(t *testing.T) {
	for _, c := range []struct {
		args        []string
		host, owner string
	}{
		{[]string{"git@github.com", "git-upload-pack 'acme/r.git'"}, "github.com", "acme"},
		{[]string{"-o", "SendEnv=GIT_PROTOCOL", "-p", "22", "git@github.com", "git-receive-pack '/acme/r.git'"}, "github.com", "acme"},
		{[]string{"-p22", "-4", "git@github.com", "git-upload-pack 'acme/r.git'"}, "github.com", "acme"},
		{[]string{"-G", "git@github.com"}, "github.com", ""},
		{[]string{"me@server", "ls"}, "server", ""},
		{nil, "", ""},
	} {
		if h, o := parseSSH(c.args); h != c.host || o != c.owner {
			t.Errorf("%q: got %q %q", c.args, h, o)
		}
	}
}

func TestGhTarget(t *testing.T) {
	t.Setenv("GH_HOST", "")
	t.Setenv("GH_REPO", "")
	repo := Repo{Remotes: []Remote{{"upstream", "", "up"}, {"origin", "", "here"}}}
	for _, c := range []struct {
		args    []string
		owner   string
		handled bool
	}{
		{[]string{"pr", "list"}, "here", true},
		{[]string{"pr", "list", "-R", "acme/r"}, "acme", true},
		{[]string{"pr", "list", "-Racme/r"}, "acme", true},
		{[]string{"pr", "list", "--repo=github.com/acme/r"}, "acme", true},
		{[]string{"pr", "list", "-R", "https://github.com/acme/r"}, "acme", true},
		{[]string{"pr", "list", "-R", "ghe.corp.com/acme/r"}, "", false},
		{[]string{"pr", "view", "https://github.com/acme/r/pull/1"}, "acme", true},
		{[]string{"pr", "comment", "1", "--body", "https://github.com/acme/r"}, "here", true},
		{[]string{"repo", "clone", "acme/r"}, "acme", true},
		{[]string{"repo", "clone", "git@github.com:acme/r.git"}, "acme", true},
		{[]string{"repo", "create", "acme/new", "--private"}, "acme", true},
		{[]string{"api", "repos/acme/r/issues"}, "acme", true},
		{[]string{"api", "/orgs/acme"}, "acme", true},
		{[]string{"api", "repos/{owner}/{repo}"}, "here", true},
		{[]string{"api", "user"}, "here", true},
		{[]string{"secret", "list", "--org", "acme"}, "acme", true},
		{[]string{"project", "list", "--owner", "@me"}, "here", true},
		{[]string{"auth", "login"}, "", false},
		{[]string{"persona", "list"}, "", false},
		{[]string{"pr", "--help"}, "", false},
		{nil, "", false},
	} {
		o, h := ghTarget(c.args, repo)
		if o != c.owner || h != c.handled {
			t.Errorf("%q: got %q %v, want %q %v", c.args, o, h, c.owner, c.handled)
		}
	}
}
