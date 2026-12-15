package repository

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/quadlet"
)

// timeout is how long a command waits for git, which clones over the
// network.
const timeout = 5 * time.Minute

// Limits of what Fetch and Catalog read from a repository.
const (
	// MaxFiles is how many files of a directory Fetch returns.
	MaxFiles = 50
	// MaxFile is the size a file of a directory stays under.
	MaxFile = 256 * 1024
	// MaxManifest is the size of a pods.yml lpod returns as a manifest.
	MaxManifest = 64 * 1024
	// MaxApplications is how many directories Catalog returns.
	MaxApplications = 200
	// MaxTags is how many tags Tags returns.
	MaxTags = 100
)

// manifestName is the file that says how Pods offers and installs an
// application.
const manifestName = "pods.yml"

// clone checks url and ref, and clones them into a new directory, which
// the caller removes with the returned func, and returns the clone's path
// and commit.
func (c Client) clone(ctx context.Context, url, ref string) (string, string, func(), error) {
	if err := ValidURL(url); err != nil {
		return "", "", nil, err
	}

	if err := ValidRef(ref); err != nil {
		return "", "", nil, err
	}

	work, err := os.MkdirTemp("", "lpod-repository-")
	if err != nil {
		return "", "", nil, err
	}

	remove := func() { _ = os.RemoveAll(work) }
	clone := filepath.Join(work, "repository")

	if err := c.Clone(ctx, url, ref, clone); err != nil {
		remove()

		return "", "", nil, err
	}

	commit, err := c.Commit(ctx, clone)
	if err != nil {
		remove()

		return "", "", nil, err
	}

	return clone, commit, remove, nil
}

// Fetch returns the files of the directory dir in the branch or tag ref of
// url, without installing them, and the nearest pods.yml: the one in dir,
// or else in a directory above it, up to the repository's root, for "lpod
// quadlet fetch URL --ref REF [--path DIR] --json". ManifestPath is the
// directory it was found in ("" for the root), which the paths of its
// sources are relative to.
//
// Nothing outside the clone is read: no part of dir may be a symlink, a
// file is only read when it's a regular file, never through a symlink, and
// a name with a newline is left out. A Quadlet's drop-ins (NAME.TYPE.d/
// FILE.conf, one directory deep, not lpod-*.conf) follow it, and count
// toward MaxFiles.
func (c Client) Fetch(ctx context.Context, url, ref, dir string) (contract.QuadletFetch, error) {
	dir = strings.TrimSuffix(dir, "/")

	if err := ValidURL(url); err != nil {
		return contract.QuadletFetch{}, err
	}

	if err := ValidRef(ref); err != nil {
		return contract.QuadletFetch{}, err
	}

	if err := ValidDir(dir); err != nil {
		return contract.QuadletFetch{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	clone, commit, remove, err := c.clone(ctx, url, ref)
	if err != nil {
		return contract.QuadletFetch{}, err
	}

	defer remove()

	if !isDirectory(clone, dir) {
		return contract.QuadletFetch{}, fmt.Errorf("%s is not a directory in the repository.", dir) //nolint:staticcheck // printed as it is
	}

	payload := contract.QuadletFetch{Contract: contract.Current, Commit: commit, Files: []contract.RepositoryFile{}}

	// The nearest pods.yml, from dir up to the root...
	for lookup := dir; ; lookup = parent(lookup) {
		if manifest, ok := readRegular(filepath.Join(clone, lookup, manifestName), MaxManifest); ok {
			payload.Manifest, payload.ManifestPath = &manifest, &lookup

			break
		}

		if lookup == "" {
			break
		}
	}

	entries, err := os.ReadDir(filepath.Join(clone, dir))
	if err != nil {
		return contract.QuadletFetch{}, err
	}

	files, dropins := []contract.RepositoryFile{}, map[string]bool{}

	// ReadDir sorts by name, byte for byte. A Quadlet's drop-in directory
	// is only noted here, and read below, right after its Quadlet...
	for _, entry := range entries {
		name := entry.Name()

		if strings.HasPrefix(name, ".") || strings.ContainsAny(name, "\n\r") {
			continue
		}

		if entry.IsDir() {
			if quadlet, ok := strings.CutSuffix(name, ".d"); ok && isQuadlet(quadlet) {
				dropins[quadlet] = true
			}

			continue
		}

		if len(files) == MaxFiles || !entry.Type().IsRegular() {
			continue
		}

		if content, ok := readRegular(filepath.Join(clone, dir, name), MaxFile-1); ok {
			files = append(files, contract.RepositoryFile{Name: name, Content: content})
		}
	}

	// Each file, and a Quadlet's drop-ins after it, up to MaxFiles in
	// all...
	for _, file := range files {
		if len(payload.Files) == MaxFiles {
			break
		}

		payload.Files = append(payload.Files, file)

		if dropins[file.Name] {
			payload.Files = readDropins(payload.Files, filepath.Join(clone, dir), file.Name)
		}
	}

	effective(payload.Files)

	return payload, nil
}

// effective gives each Quadlet among files its effective directives, with
// the drop-ins among files merged in, which readDropins put right after
// it, in the order of their names.
func effective(files []contract.RepositoryFile) {
	for i := range files {
		if !isQuadlet(files[i].Name) {
			continue
		}

		var dropins []string
		for _, file := range files[i+1:] {
			if !strings.HasPrefix(file.Name, files[i].Name+".d/") {
				break
			}

			dropins = append(dropins, file.Content)
		}

		if merged, err := quadlet.Merge(files[i].Name, files[i].Content, dropins); err == nil {
			files[i].Effective = quadlet.Effective(merged)
		}
	}
}

// quadletTypes are the extensions of the Quadlets whose drop-ins Fetch
// returns.
var quadletTypes = []string{"container", "pod", "volume", "network", "kube", "image", "build"}

// dropinPattern is a drop-in's file name that "lpod APP files write"
// takes.
var dropinPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*\.conf$`)

// isQuadlet says whether name is NAME.TYPE, with TYPE a Quadlet type.
func isQuadlet(name string) bool {
	i := strings.LastIndex(name, ".")

	return i > 0 && slices.Contains(quadletTypes, name[i+1:])
}

// readDropins appends to files the drop-ins of quadlet in dir, as
// "QUADLET.d/FILE.conf", the name "lpod APP files" gives them, until
// files holds MaxFiles. Only regular files directly in the directory are
// read, never through a symlink, and lpod's own drop-ins (lpod-*.conf)
// are left out.
func readDropins(files []contract.RepositoryFile, dir, quadlet string) []contract.RepositoryFile {
	entries, err := os.ReadDir(filepath.Join(dir, quadlet+".d"))
	if err != nil {
		return files
	}

	for _, entry := range entries {
		name := entry.Name()

		if len(files) == MaxFiles {
			break
		}

		if !dropinPattern.MatchString(name) || strings.HasPrefix(name, "lpod-") || !entry.Type().IsRegular() {
			continue
		}

		if content, ok := readRegular(filepath.Join(dir, quadlet+".d", name), MaxFile-1); ok {
			files = append(files, contract.RepositoryFile{Name: quadlet + ".d/" + name, Content: content})
		}
	}

	return files
}

// Catalog returns the pods.yml of every directory at the root of the
// branch or tag ref of url that has one, by the directory's name, so a tool
// such as Pods can offer each as an application, for "lpod quadlet catalog
// URL --ref REF --json". Hidden directories, symlinks and a pods.yml that
// isn't a regular file of at most 64 KiB are left out.
func (c Client) Catalog(ctx context.Context, url, ref string) (contract.QuadletCatalog, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	clone, commit, remove, err := c.clone(ctx, url, ref)
	if err != nil {
		return contract.QuadletCatalog{}, err
	}

	defer remove()

	entries, err := os.ReadDir(clone)
	if err != nil {
		return contract.QuadletCatalog{}, err
	}

	payload := contract.QuadletCatalog{Contract: contract.Current, Commit: commit, Applications: []contract.CatalogApplication{}}

	for _, entry := range entries {
		name := entry.Name()

		if len(payload.Applications) == MaxApplications || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "\n\r") || !entry.IsDir() {
			continue
		}

		if manifest, ok := readRegular(filepath.Join(clone, name, manifestName), MaxManifest); ok {
			payload.Applications = append(payload.Applications, contract.CatalogApplication{Path: name, Manifest: manifest})
		}
	}

	return payload, nil
}

// errNoBranch is the message for "quadlet head" without --ref.
var errNoBranch = errors.New("Pass the branch with --ref.") //nolint:staticcheck // printed as it is

// Head returns the newest commit of the branch of url, without cloning, or
// a null commit when the repository has no such branch, such as for a tag,
// for "lpod quadlet head URL --ref BRANCH --json".
func (c Client) Head(ctx context.Context, url, branch string) (contract.QuadletHead, error) {
	if branch == "" {
		return contract.QuadletHead{}, errNoBranch
	}

	if err := ValidURL(url); err != nil {
		return contract.QuadletHead{}, err
	}

	if err := ValidRef(branch); err != nil {
		return contract.QuadletHead{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	refs, err := c.LsRemote(ctx, url, "--heads", "refs/heads/"+branch)
	if err != nil {
		return contract.QuadletHead{}, err
	}

	payload := contract.QuadletHead{Contract: contract.Current, Branch: branch}

	for _, ref := range refs {
		if ref.Name == "refs/heads/"+branch {
			payload.Commit = contract.String(ref.Commit)

			break
		}
	}

	return payload, nil
}

// Tags returns the tags of url, newest version first, each with the commit
// it points at, without cloning, for "lpod quadlet tags URL --json". Up to
// MaxTags, so a tool such as Pods can offer to update an application to a
// newer release. A tag "quadlet fetch --ref" would refuse is left out.
func (c Client) Tags(ctx context.Context, url string) (contract.QuadletTags, error) {
	if err := ValidURL(url); err != nil {
		return contract.QuadletTags{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	refs, err := c.LsRemote(ctx, url, "--tags")
	if err != nil {
		return contract.QuadletTags{}, err
	}

	return contract.QuadletTags{Contract: contract.Current, Tags: SortTags(refs)}, nil
}

// SortTags reads ls-remote's tags, newest version first. An annotated tag
// is listed twice: as the tag object, and peeled ("TAG^{}") as the commit
// it points at, which is the one kept.
func SortTags(refs []Ref) []contract.QuadletTag {
	commits := map[string]string{}
	peeled := map[string]string{}

	for _, ref := range refs {
		name, ok := strings.CutPrefix(ref.Name, "refs/tags/")
		if !ok {
			continue
		}

		if tag, isPeeled := strings.CutSuffix(name, "^{}"); isPeeled {
			peeled[tag] = ref.Commit
		} else {
			commits[name] = ref.Commit
		}
	}

	tags := []contract.QuadletTag{}

	for name, commit := range commits {
		if ValidRef(name) != nil {
			continue
		}

		if peeledCommit, ok := peeled[name]; ok {
			commit = peeledCommit
		}

		tags = append(tags, contract.QuadletTag{Name: name, Commit: commit[:min(7, len(commit))]})
	}

	// A pre-release, such as v1.2.0-rc.1, comes after its release...
	slices.SortFunc(tags, func(a, b contract.QuadletTag) int {
		return cmp.Or(-CompareVersions(releaseKey(a.Name), releaseKey(b.Name)), strings.Compare(a.Name, b.Name))
	})

	return tags[:min(MaxTags, len(tags))]
}

// releaseKey is name with its first "-" as "~", which CompareVersions puts
// before the end of a version, so "v1.2.0-rc.1" sorts before "v1.2.0".
func releaseKey(name string) string {
	return strings.Replace(name, "-", "~", 1)
}

// CompareVersions compares two versions as Debian does, and as "sort -V"
// does for names without a file extension: digits by their value, and the
// rest by character, where "~" comes before anything, even the end, and a
// letter before any other character.
func CompareVersions(a, b string) int {
	for a != "" || b != "" {
		var aText, bText string
		aText, a = splitPrefix(a, false)
		bText, b = splitPrefix(b, false)

		if c := compareText(aText, bText); c != 0 {
			return c
		}

		var aDigits, bDigits string
		aDigits, a = splitPrefix(a, true)
		bDigits, b = splitPrefix(b, true)

		if c := compareNumbers(aDigits, bDigits); c != 0 {
			return c
		}
	}

	return 0
}

// splitPrefix splits s after its leading digits, or after its leading
// non-digits.
func splitPrefix(s string, digits bool) (string, string) {
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9') == digits {
		i++
	}

	return s[:i], s[i:]
}

// order is a character's place in a version, as Debian has it.
func order(c byte, end bool) int {
	switch {
	case end:
		return 0
	case c == '~':
		return -1
	case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		return int(c)
	}

	return int(c) + 256
}

// compareText compares the non-digit parts of two versions.
func compareText(a, b string) int {
	for i := 0; i < len(a) || i < len(b); i++ {
		var ca, cb byte
		if i < len(a) {
			ca = a[i]
		}

		if i < len(b) {
			cb = b[i]
		}

		if c := cmp.Compare(order(ca, i >= len(a)), order(cb, i >= len(b))); c != 0 {
			return c
		}
	}

	return 0
}

// compareNumbers compares the digit parts of two versions by their value.
func compareNumbers(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")

	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

// isDirectory says whether dir is a directory in clone, with no part of
// its path a symlink, which could lead out of the clone.
func isDirectory(clone, dir string) bool {
	current := clone

	for _, part := range strings.Split(dir, "/") {
		if part == "" {
			continue
		}

		current = filepath.Join(current, part)

		info, err := os.Lstat(current)
		if err != nil || !info.IsDir() {
			return false
		}
	}

	return true
}

// parent is the directory above dir in a repository, "" for the root's
// own directories.
func parent(dir string) string {
	if i := strings.LastIndex(dir, "/"); i >= 0 {
		return dir[:i]
	}

	return ""
}

// readRegular reads path when it's a regular file of at most limit bytes,
// never through a symlink.
func readRegular(path string, limit int64) (string, bool) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", false
	}

	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return "", false
	}

	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(content)) > limit {
		return "", false
	}

	return string(content), true
}
