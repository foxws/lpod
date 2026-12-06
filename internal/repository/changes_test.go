package repository

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/runner"
)

// localGit is a git repository in a temporary directory, which Changes
// clones over file://, as a server that hands out history without file
// contents.
type localGit struct {
	t   *testing.T
	dir string
}

func newLocalGit(t *testing.T) *localGit {
	t.Helper()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git isn't installed")
	}

	repo := &localGit{t: t, dir: t.TempDir()}
	repo.run("init", "--quiet", "--initial-branch=main")
	repo.run("config", "uploadpack.allowFilter", "true")

	return repo
}

func (r *localGit) run(args ...string) string {
	r.t.Helper()

	cmd := exec.Command("git", append([]string{"-C", r.dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")

	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}

	return strings.TrimSpace(string(out))
}

// commit writes files ("" removes one), commits them, and returns the
// commit's short ID.
func (r *localGit) commit(files map[string]string) string {
	r.t.Helper()

	for name, content := range files {
		path := filepath.Join(r.dir, name)

		if content == "" {
			if err := os.Remove(path); err != nil {
				r.t.Fatal(err)
			}

			continue
		}

		write(r.t, path, content)
	}

	r.run("add", "--all")
	r.run("commit", "--quiet", "--allow-empty", "--message", "change")

	return r.run("rev-parse", "--short", "HEAD")
}

// client runs the host's git, with https://example.test/local.git as this
// repository, which only a test may clone from a local path.
func (r *localGit) client(calls *[]string) Client {
	return Client{Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		*calls = append(*calls, strings.Join(args, " "))
		args = slices.Clone(args)

		for i, arg := range args {
			switch arg {
			case "protocol.file.allow=never":
				args[i] = "protocol.file.allow=always"
			case "https://example.test/local.git":
				args[i] = "file://" + r.dir
			}
		}

		return runner.Exec(ctx, name, args...)
	}}
}

func TestChangesWithGit(t *testing.T) {
	repo := newLocalGit(t)
	installed := repo.commit(map[string]string{
		"apps/pods.yml":           "name: apps\n",
		"apps/web/web.container":  "[Container]\n",
		"apps/db/db.container":    "[Container]\n",
		"apps/own/pods.yml":       "name: own\n",
		"apps/own/own.container":  "[Container]\n",
		"memos/memos.container":   "[Container]\n",
		"gone/gone.container":     "[Container]\n",
		"README.md":               "catalog\n",
		"nested/deep/x.container": "[Container]\n",
	})
	repo.commit(map[string]string{"apps/web/web.container": "[Container]\nImage=web\n"})
	repo.commit(map[string]string{"apps/pods.yml": "name: apps, again\n"})
	repo.commit(map[string]string{"gone/gone.container": ""})
	repo.commit(map[string]string{"nested/pods.yml": "name: nested\n"})
	head := repo.run("rev-parse", "HEAD")
	manifest := repo.run("log", "-1", "--format=%H", "--", "apps/pods.yml")

	var calls []string

	payload, err := repo.client(&calls).Changes(context.Background(), "https://example.test/local.git", "main", []PathSince{
		{Path: "memos", Since: installed},
		{Path: "apps/web/", Since: installed},
		{Path: "apps/db", Since: installed},
		{Path: "apps/own", Since: installed},
		{Path: "gone", Since: installed},
		{Path: "nested/deep", Since: installed},
		{Path: "memos", Since: "0123456789"},
		{Path: "", Since: installed},
	})
	if err != nil {
		t.Fatal(err)
	}

	if payload.Commit != head || payload.Branch != "main" {
		t.Errorf("head = %q %q, want main %q", payload.Branch, payload.Commit, head)
	}

	want := []struct {
		changed bool
		commit  string
	}{
		{false, repo.run("log", "-1", "--format=%H", "--", "memos")},
		// The directory itself changed, and later the pods.yml above it,
		// which is the newest commit of the two...
		{true, manifest},
		// Only the pods.yml above it, which is the nearest one, changed...
		{true, manifest},
		// That one changed too, but its own pods.yml is the nearest...
		{false, repo.run("log", "-1", "--format=%H", "--", "apps/own")},
		{true, ""},
		// A pods.yml above it was added, which is its nearest one now...
		{true, head},
		// A commit the branch doesn't have...
		{true, repo.run("log", "-1", "--format=%H", "--", "memos")},
		{true, head},
	}

	for i, change := range payload.Paths {
		commit := ""
		if change.Commit != nil {
			commit = *change.Commit
		}

		if change.Changed != want[i].changed || commit != want[i].commit {
			t.Errorf("%q: changed %v at %q, want %v at %q", change.Path, change.Changed, commit, want[i].changed, want[i].commit)
		}
	}

	if payload.Paths[1].Path != "apps/web/" || payload.Paths[1].Since != installed {
		t.Errorf("path = %+v, want it as it was asked", payload.Paths[1])
	}

	clones := 0

	for _, call := range calls {
		if strings.Contains(call, " clone ") {
			clones++
		}
	}

	if clones != 1 {
		t.Errorf("cloned %d times, want once: %v", clones, calls)
	}
}

func TestChangesSeesADropin(t *testing.T) {
	repo := newLocalGit(t)
	installed := repo.commit(map[string]string{
		"stry/stry.container":               "[Container]\n",
		"stry/stry.container.d/memory.conf": "[Container]\nMemory=1G\n",
		"other/other.container":             "[Container]\n",
	})
	repo.commit(map[string]string{"stry/stry.container.d/memory.conf": "[Container]\nMemory=2G\n"})
	head := repo.run("rev-parse", "HEAD")

	var calls []string

	payload, err := repo.client(&calls).Changes(context.Background(), "https://example.test/local.git", "main", []PathSince{
		{Path: "stry", Since: installed},
		{Path: "other", Since: installed},
	})
	if err != nil {
		t.Fatal(err)
	}

	if change := payload.Paths[0]; !change.Changed || change.Commit == nil || *change.Commit != head {
		t.Errorf("stry: got %+v, want a change at %s", change, head)
	}

	if change := payload.Paths[1]; change.Changed {
		t.Errorf("other: got %+v, want no change", change)
	}
}

func TestChangesOfABranchThatIsntThere(t *testing.T) {
	repo := newLocalGit(t)
	installed := repo.commit(map[string]string{"memos/memos.container": "[Container]\n"})

	var calls []string

	_, err := repo.client(&calls).Changes(context.Background(), "https://example.test/local.git", "nope", []PathSince{{Path: "memos", Since: installed}})
	if err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("err = %v, want the branch that isn't there", err)
	}
}

func TestChangesRefusesBeforeCloning(t *testing.T) {
	for _, test := range []struct{ url, branch, want string }{
		{"https://example.test/a.git", "", "Pass the branch with --ref."},
		{"file:///etc", "main", "Use an https://"},
		{"https://example.test/a.git", "--upload-pack=touch", "Invalid branch"},
	} {
		f := &fakeGit{t: t}

		_, err := f.client().Changes(context.Background(), test.url, test.branch, []PathSince{{Path: "a", Since: "abcdef0"}})
		if err == nil || !strings.Contains(err.Error(), test.want) || len(f.calls) != 0 {
			t.Errorf("%s %s: err = %v, calls %v, want %q before git", test.url, test.branch, err, f.calls, test.want)
		}
	}
}

func TestReadPaths(t *testing.T) {
	paths, err := ReadPaths(strings.NewReader(`{"paths": [{"path": "adguardhome", "since": "abef84e"}, {"path": "", "since": "6d41e3e8bf7b665d763e12a3ed955087dbee60aa"}]}`))
	if err != nil {
		t.Fatal(err)
	}

	if want := []PathSince{{"adguardhome", "abef84e"}, {"", "6d41e3e8bf7b665d763e12a3ed955087dbee60aa"}}; !slices.Equal(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}

	many := `{"paths": [` + strings.Repeat(`{"path": "a", "since": "abcdef0"},`, MaxPaths) + `{"path": "a", "since": "abcdef0"}]}`

	for _, test := range []struct{ input, want string }{
		{``, "Pass {"},
		{`{"paths": []}`, "Pass {"},
		{many, "with 1 to 200 paths"},
		{`{"paths": [{"path": "../etc", "since": "abcdef0"}]}`, "Invalid directory: ../etc."},
		{`{"paths": [{"path": "/etc", "since": "abcdef0"}]}`, "Invalid directory: /etc."},
		{`{"paths": [{"path": "a", "since": "abcdef"}]}`, "Invalid commit: abcdef."},
		{`{"paths": [{"path": "a", "since": "HEAD~1"}]}`, "Invalid commit: HEAD~1."},
		{`{"paths": [{"path": "a", "since": "--all"}]}`, "Invalid commit: --all."},
		{`{"paths": [{"path": "a", "since": "ABCDEF0"}]}`, "Invalid commit"},
		{`{"paths": [{"path": "a"}]}`, "Invalid commit"},
	} {
		if _, err := ReadPaths(strings.NewReader(test.input)); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%.60s: err = %v, want %q", test.input, err, test.want)
		}
	}
}

func TestChangePathspecs(t *testing.T) {
	tree := map[string]treeEntry{
		"pods.yml":          {"100644", "blob"},
		"a":                 {"040000", "tree"},
		"a/b":               {"040000", "tree"},
		"a/b/c":             {"040000", "tree"},
		"a/pods.yml":        {"120000", "blob"},
		"a/b/pods.yml":      {"100644", "blob"},
		"x":                 {"040000", "tree"},
		"x/pods.yml":        {"040000", "tree"},
		"x/pods.yml/inside": {"100644", "blob"},
	}

	for dir, want := range map[string][]string{
		"":      {"."},
		"a/b":   {"a/b"},
		"a/b/c": {"a/b/c", "a/b/pods.yml"},
		// A symlink or a directory named pods.yml isn't a manifest...
		"a": {"a", "pods.yml"},
		"x": {"x", "pods.yml"},
	} {
		if got := changePathspecs(tree, dir); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", dir, got, want)
		}
	}

	if got := changePathspecs(map[string]treeEntry{}, "a/b"); !slices.Equal(got, []string{"a/b", "a/pods.yml", "pods.yml"}) {
		t.Errorf("without a pods.yml: %v", got)
	}
}
