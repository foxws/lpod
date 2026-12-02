package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/runner"
)

// MaxPaths is how many paths Changes answers in one call.
const MaxPaths = 200

// maxPathsDocument is the size of the paths Changes reads from stdin.
const maxPathsDocument = 64 * 1024

// sincePattern is a commit's ID, in full or shortened, as "git rev-parse
// --short" prints it, which can't be an option or name another revision.
var sincePattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// errNoPaths is the message for paths that aren't a document of 1 to
// MaxPaths paths.
var errNoPaths = fmt.Errorf(`Pass {"paths": [{"path": ..., "since": ...}]} on stdin, with 1 to %d paths.`, MaxPaths) //nolint:staticcheck // printed as it is

// errChangesStdin is the message for "quadlet changes" without --stdin.
var errChangesStdin = errors.New("Pass the paths on stdin, with --stdin.") //nolint:staticcheck // printed as it is

// PathSince is a directory of a repository, "" for its root, and the
// commit it was installed at, which Changes compares the branch with.
type PathSince struct {
	Path  string `json:"path"`
	Since string `json:"since"`
}

// RequirePathsStdin refuses "quadlet changes" without --stdin, which is the
// only way it reads its paths.
func RequirePathsStdin(stdin bool) error {
	if !stdin {
		return errChangesStdin
	}

	return nil
}

// ReadPaths reads {"paths": [{"path", "since"}]} from r, 1 to MaxPaths of
// them, and checks each path like "quadlet fetch --path" and each since as
// a commit's ID of 7 to 40 hex digits.
func ReadPaths(r io.Reader) ([]PathSince, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxPathsDocument+1))
	if err != nil {
		return nil, err
	}

	if len(data) > maxPathsDocument {
		return nil, errNoPaths
	}

	var document struct {
		Paths []PathSince `json:"paths"`
	}

	if err := json.Unmarshal(data, &document); err != nil || len(document.Paths) == 0 || len(document.Paths) > MaxPaths {
		return nil, errNoPaths
	}

	for _, path := range document.Paths {
		if err := ValidDir(strings.TrimSuffix(path.Path, "/")); err != nil {
			return nil, err
		}

		if !sincePattern.MatchString(path.Since) {
			return nil, fmt.Errorf("Invalid commit: %s. Pass a commit's ID of 7 to 40 hex digits.", path.Since) //nolint:staticcheck // printed as it is
		}
	}

	return document.Paths, nil
}

// treeEntry is a file or directory of the branch's newest commit, as "git
// ls-tree" prints it.
type treeEntry struct {
	mode, kind string
}

// Changes says, for each directory of the branch of url, whether it or its
// nearest pods.yml changed since the commit it was installed at, for "lpod
// quadlet changes URL --ref BRANCH --stdin --json". It clones the branch
// once, with its history but without the contents of its files, and asks
// git for the rest, so a whole catalog on one branch costs one clone.
//
// A directory that changed, that's gone from the branch, or whose commit
// isn't in the branch's history, such as after a force-push, has changed.
func (c Client) Changes(ctx context.Context, url, branch string, paths []PathSince) (contract.QuadletChanges, error) {
	if branch == "" {
		return contract.QuadletChanges{}, errNoBranch
	}

	if err := ValidURL(url); err != nil {
		return contract.QuadletChanges{}, err
	}

	if err := ValidRef(branch); err != nil {
		return contract.QuadletChanges{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	work, err := os.MkdirTemp("", "lpod-repository-")
	if err != nil {
		return contract.QuadletChanges{}, err
	}

	defer func() { _ = os.RemoveAll(work) }()

	clone := filepath.Join(work, "repository")

	if _, err := c.git(ctx, "clone", "--quiet", "--filter=blob:none", "--no-checkout", "--single-branch", "--branch", branch, "--", url, clone); err != nil {
		return contract.QuadletChanges{}, err
	}

	history := history{client: c, clone: clone, ancestors: map[string]string{}}

	head, err := history.resolve(ctx, "HEAD")
	if err != nil {
		return contract.QuadletChanges{}, err
	}

	if head == "" {
		return contract.QuadletChanges{}, fmt.Errorf("The branch %s has no commits.", branch) //nolint:staticcheck // printed as it is
	}

	tree, err := history.tree(ctx)
	if err != nil {
		return contract.QuadletChanges{}, err
	}

	payload := contract.QuadletChanges{Contract: contract.Current, Branch: branch, Commit: head, Paths: []contract.QuadletPathChange{}}

	for _, path := range paths {
		change, err := history.change(ctx, tree, path)
		if err != nil {
			return contract.QuadletChanges{}, err
		}

		payload.Paths = append(payload.Paths, change)
	}

	return payload, nil
}

// history asks git about a clone made without the contents of its files.
type history struct {
	client Client
	clone  string
	// ancestors is the full ID of each commit given as since that's in the
	// branch's history, or "" when it isn't, so each is asked once.
	ancestors map[string]string
}

// git runs git in the clone. Pathspecs are taken literally, so a path
// can't be a glob or magic such as ":(top)", and git never fetches the
// contents of a file it lacks, which would be another trip to the remote
// for each one: a command that needs them fails instead.
func (h history) git(ctx context.Context, args ...string) ([]byte, error) {
	return h.client.gitWith(ctx, []string{"GIT_NO_LAZY_FETCH=1"}, append([]string{"--literal-pathspecs", "-C", h.clone}, args...)...)
}

// resolve returns the full ID of the commit rev, or "" when the clone has
// no such commit.
func (h history) resolve(ctx context.Context, rev string) (string, error) {
	out, err := h.git(ctx, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if runner.ExitCode(err) == 1 {
		return "", nil
	} else if err != nil {
		return "", err
	}

	return strings.TrimSpace(string(out)), nil
}

// tree lists every file and directory of the branch's newest commit, by
// path, which only needs the clone's trees.
func (h history) tree(ctx context.Context) (map[string]treeEntry, error) {
	out, err := h.git(ctx, "ls-tree", "-r", "-t", "-z", "--full-tree", "HEAD")
	if err != nil {
		return nil, err
	}

	tree := map[string]treeEntry{}

	// Each entry is "MODE TYPE ID<TAB>PATH", ended by NUL...
	for line := range strings.SplitSeq(string(out), "\x00") {
		info, path, ok := strings.Cut(line, "\t")
		if fields := strings.Fields(info); ok && len(fields) == 3 {
			tree[path] = treeEntry{mode: fields[0], kind: fields[1]}
		}
	}

	return tree, nil
}

// change answers whether path changed between its since and HEAD.
func (h history) change(ctx context.Context, tree map[string]treeEntry, path PathSince) (contract.QuadletPathChange, error) {
	change := contract.QuadletPathChange{Path: path.Path, Since: path.Since, Changed: true}
	dir := strings.TrimSuffix(path.Path, "/")

	// A directory that's gone from the branch has changed, and has no
	// newest commit...
	if dir != "" && tree[dir].kind != "tree" {
		return change, nil
	}

	pathspecs := changePathspecs(tree, dir)

	out, err := h.git(ctx, append([]string{"log", "-1", "--format=%H", "HEAD", "--"}, pathspecs...)...)
	if err != nil {
		return contract.QuadletPathChange{}, err
	}

	change.Commit = contract.String(strings.TrimSpace(string(out)))

	since, err := h.ancestor(ctx, path.Since)
	if err != nil || since == "" {
		return change, err
	}

	// diff-tree only compares the IDs of trees and files, so it doesn't
	// need their contents. It exits with 1 when they differ...
	_, err = h.git(ctx, append([]string{"diff-tree", "--quiet", "-r", "--no-renames", since, "HEAD", "--"}, pathspecs...)...)

	switch runner.ExitCode(err) {
	case 1:
		return change, nil
	case 0:
		change.Changed = false

		return change, nil
	}

	return contract.QuadletPathChange{}, err
}

// ancestor returns the full ID of since when it's a commit in the branch's
// history, or "" when it's one of another branch, one a force-push
// dropped, or not a commit at all.
func (h history) ancestor(ctx context.Context, since string) (string, error) {
	if commit, ok := h.ancestors[since]; ok {
		return commit, nil
	}

	commit, err := h.resolve(ctx, since)
	if err != nil {
		return "", err
	}

	if commit != "" {
		_, err = h.git(ctx, "merge-base", "--is-ancestor", commit, "HEAD")

		switch runner.ExitCode(err) {
		case 0:
		case 1:
			commit = ""
		default:
			return "", err
		}
	}

	h.ancestors[since] = commit

	return commit, nil
}

// changePathspecs are the paths whose change changes how dir installs: dir
// itself ("." for the root), and the pods.yml of each directory above it,
// up to the nearest one Fetch picks. A pods.yml closer to dir than that
// one, which is gone now, or one further up, which was added, is a change
// as well, and the pods.yml in dir is part of dir.
func changePathspecs(tree map[string]treeEntry, dir string) []string {
	if dir == "" {
		return []string{"."}
	}

	pathspecs := []string{dir}

	if isManifest(tree, dir+"/"+manifestName) {
		return pathspecs
	}

	for lookup := parent(dir); ; lookup = parent(lookup) {
		manifest := manifestName
		if lookup != "" {
			manifest = lookup + "/" + manifestName
		}

		pathspecs = append(pathspecs, manifest)

		if isManifest(tree, manifest) || lookup == "" {
			return pathspecs
		}
	}
}

// isManifest says whether path is a pods.yml Fetch reads: a regular file,
// not a symlink.
func isManifest(tree map[string]treeEntry, path string) bool {
	entry := tree[path]

	return entry.kind == "blob" && (entry.mode == "100644" || entry.mode == "100755")
}
