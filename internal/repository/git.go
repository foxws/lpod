// Package repository reads Quadlet applications from Git repositories, for
// "lpod quadlet fetch|catalog|tags|head --json". It runs the git command
// behind one Client, as lpod runs podman and systemctl (see #59), with the
// same protections as the bash script: no local or ext:: transports, no
// prompt for credentials, and a URL, branch and directory checked before git
// runs, so neither git nor a path can be pointed anywhere else.
package repository

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/foxws/lpod/internal/runner"
)

// Client runs git.
type Client struct {
	// Binary is the git to run, "git" by default.
	Binary string
	Run    runner.Func
}

// urlPattern is a repository URL lpod clones: https://, ssh:// or git@,
// never a local path, file:// or another transport such as ext::.
var urlPattern = regexp.MustCompile(`^(https://|ssh://|git@)[A-Za-z0-9][A-Za-z0-9._~:/@%+-]*$`)

// refPattern is a branch or tag, which can't be an option.
var refPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// dirPattern is a directory in a repository, which can't be absolute.
var dirPattern = regexp.MustCompile(`^[A-Za-z0-9._-][A-Za-z0-9._/-]*$`)

// errURL is the message for a URL lpod doesn't clone.
var errURL = errors.New("Use an https://, ssh:// or git@ repository URL.") //nolint:staticcheck // printed as it is

// ValidURL checks a repository's URL.
func ValidURL(url string) error {
	if !urlPattern.MatchString(url) {
		return errURL
	}

	return nil
}

// ValidRef checks a branch or tag.
func ValidRef(ref string) error {
	if !refPattern.MatchString(ref) || strings.Contains(ref, "..") {
		return fmt.Errorf("Invalid branch or tag: %s.", ref) //nolint:staticcheck // printed as it is
	}

	return nil
}

// ValidDir checks a directory in a repository. "" is its root.
func ValidDir(dir string) error {
	if dir != "" && (!dirPattern.MatchString(dir) || strings.Contains(dir, "..")) {
		return fmt.Errorf("Invalid directory: %s.", dir) //nolint:staticcheck // printed as it is
	}

	return nil
}

// git runs git with args, through env so it never prompts for credentials,
// and with the local and ext:: transports turned off. Git LFS, when the
// host has it, never downloads a file: a repository's .lfsconfig names the
// server it downloads from, which could be any address the host reaches,
// and Quadlets are never LFS files.
func (c Client) git(ctx context.Context, args ...string) ([]byte, error) {
	return c.gitWith(ctx, nil, args...)
}

// gitWith runs git like git, with the variables env ("NAME=VALUE") set as
// well.
func (c Client) gitWith(ctx context.Context, env []string, args ...string) ([]byte, error) {
	binary := c.Binary
	if binary == "" {
		binary = "git"
	}

	command := append(append([]string{"GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1"}, env...), binary, "-c", "protocol.ext.allow=never", "-c", "protocol.file.allow=never")

	return c.Run(ctx, "env", append(command, args...)...)
}

// Clone makes a shallow clone of the branch or tag ref of url into dir.
func (c Client) Clone(ctx context.Context, url, ref, dir string) error {
	_, err := c.git(ctx, "clone", "--quiet", "--depth", "1", "--branch", ref, "--", url, dir)

	return err
}

// Commit is the short ID of the commit the clone in dir is at.
func (c Client) Commit(ctx context.Context, dir string) (string, error) {
	out, err := c.git(ctx, "-C", dir, "rev-parse", "--short", "HEAD")

	return strings.TrimSpace(string(out)), err
}

// Ref is a branch or tag of a repository, and the commit it points at.
type Ref struct {
	Name   string
	Commit string
}

// LsRemote runs "git ls-remote" with flag, "--heads" or "--tags", for
// url, and for the refs patterns only when there are any, such as
// "refs/heads/main". It reads its "COMMIT<TAB>REF" lines, without cloning.
func (c Client) LsRemote(ctx context.Context, url, flag string, patterns ...string) ([]Ref, error) {
	out, err := c.git(ctx, append([]string{"ls-remote", flag, "--", url}, patterns...)...)
	if err != nil {
		return nil, err
	}

	var refs []Ref

	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if commit, name, ok := strings.Cut(line, "\t"); ok {
			refs = append(refs, Ref{Name: name, Commit: commit})
		}
	}

	return refs, nil
}
