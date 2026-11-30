package mounts

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/foxws/lpod/internal/atomicfile"
	"github.com/foxws/lpod/internal/contract"
)

// MaxFile is the size of a file "lpod APP mount read" and "write" take, at
// most.
const MaxFile = 1024 * 1024

// Files are the files a container sees through its bind mounts.
type Files struct {
	// Container is the container Quadlet's name without .container, for
	// messages.
	Container string
	Binds     []Bind
}

// errFileSize is the message for a file that's too large.
var errFileSize = fmt.Errorf("A file can be %d KiB at most.", MaxFile/1024) //nolint:staticcheck // printed as it is

// resolved is a path inside the container, and the file on the host it is.
type resolved struct {
	Path string
	Host string
	Bind Bind
}

// resolve finds the file on the host that path, inside the container, is.
// It refuses a path that isn't absolute and clean, isn't under one of the
// container's bind mounts or is a mount itself, or goes through a symlink
// on the host below the mount's folder, so nothing outside that folder is
// touched. A change also needs a mount that isn't read-only.
func (f Files) resolve(path string, change bool) (resolved, error) {
	if !strings.HasPrefix(path, "/") || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return resolved{}, fmt.Errorf("%s isn't an absolute, clean path inside the container.", path) //nolint:staticcheck // printed as it is
	}

	var bind *Bind

	// The most specific mount wins, as it does in the container...
	for i, candidate := range f.Binds {
		if path != candidate.Destination && !strings.HasPrefix(path, strings.TrimSuffix(candidate.Destination, "/")+"/") {
			continue
		}

		if bind == nil || len(candidate.Destination) > len(bind.Destination) {
			bind = &f.Binds[i]
		}
	}

	switch {
	case bind == nil:
		return resolved{}, fmt.Errorf("%s isn't in a folder %s bind-mounts from the host.", path, f.Container) //nolint:staticcheck // printed as it is
	case path == bind.Destination:
		return resolved{}, fmt.Errorf("%s is the mount itself, not a file in it.", path) //nolint:staticcheck // printed as it is
	case change && bind.ReadOnly:
		return resolved{}, fmt.Errorf("%s mounts %s read-only, so lpod leaves it alone.", f.Container, bind.Destination) //nolint:staticcheck // printed as it is
	}

	if info, err := os.Stat(bind.Source); err != nil || !info.IsDir() {
		return resolved{}, fmt.Errorf("%s, the folder of %s, isn't on the host.", bind.Source, bind.Destination) //nolint:staticcheck // printed as it is
	}

	relative := strings.TrimPrefix(strings.TrimPrefix(path, bind.Destination), "/")
	host := bind.Source

	// Each part below the mount's folder that's there must be a real
	// folder or file, never a symlink...
	for _, part := range strings.Split(relative, "/") {
		host = filepath.Join(host, part)

		info, err := os.Lstat(host)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}

		if err != nil {
			return resolved{}, err
		}

		if info.Mode()&os.ModeSymlink != 0 {
			return resolved{}, fmt.Errorf("%s goes through a symlink on the host, which lpod leaves alone.", path) //nolint:staticcheck // printed as it is
		}
	}

	return resolved{Path: path, Host: filepath.Join(bind.Source, relative), Bind: *bind}, nil
}

// regular says whether the file at host is there, and refuses one that's
// a folder or anything but a plain file.
func regular(file resolved) (bool, error) {
	info, err := os.Lstat(file.Host)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	case !info.Mode().IsRegular():
		return false, fmt.Errorf("%s isn't a file.", file.Path) //nolint:staticcheck // printed as it is
	default:
		return true, nil
	}
}

// Read is the file at path, or nil when there's none, for "lpod APP mount
// read PATH --json".
func (f Files) Read(path string) (*contract.MountFile, error) {
	file, err := f.resolve(path, false)
	if err != nil {
		return nil, err
	}

	exists, err := regular(file)
	if err != nil || !exists {
		return nil, err
	}

	opened, err := os.Open(file.Host)
	if err != nil {
		return nil, err
	}

	defer func() { _ = opened.Close() }()

	content, err := io.ReadAll(io.LimitReader(opened, MaxFile+1))
	if err != nil {
		return nil, err
	}

	if len(content) > MaxFile {
		return nil, errFileSize
	}

	return &contract.MountFile{Path: file.Path, Host: file.Host, Content: string(content)}, nil
}

// Write writes the file at path from r, for "lpod APP mount write PATH
// --stdin --json", with the folders it needs: through a file next to it
// that replaces it, so the container never reads half of one. A file
// that's there keeps its mode, and a new one is readable by everyone.
func (f Files) Write(path string, r io.Reader) (contract.MountedFile, error) {
	file, err := f.resolve(path, true)
	if err != nil {
		return contract.MountedFile{}, err
	}

	exists, err := regular(file)
	if err != nil {
		return contract.MountedFile{}, err
	}

	// It's read whole first, so a file that's too large changes nothing...
	content, err := io.ReadAll(io.LimitReader(r, MaxFile+1))
	if err != nil {
		return contract.MountedFile{}, err
	}

	if len(content) > MaxFile {
		return contract.MountedFile{}, errFileSize
	}

	mode := os.FileMode(0o644)

	if exists {
		if info, err := os.Stat(file.Host); err == nil {
			mode = info.Mode().Perm()
		}
	}

	if err := atomicfile.WriteMode(file.Host, string(content), mode); err != nil {
		return contract.MountedFile{}, err
	}

	return contract.MountedFile{Path: file.Path, Host: file.Host}, nil
}

// Rename moves the file at from to to, for "lpod APP mount rename FROM TO
// --json", replacing a file that's there. Both are in the same mount, so
// the rename is one step, which the container sees all at once.
func (f Files) Rename(from, to string) error {
	source, err := f.resolve(from, true)
	if err != nil {
		return err
	}

	target, err := f.resolve(to, true)
	if err != nil {
		return err
	}

	if source.Bind != target.Bind {
		return fmt.Errorf("%s and %s are in different mounts.", from, to) //nolint:staticcheck // printed as it is
	}

	exists, err := regular(source)
	if err != nil {
		return err
	}

	if !exists {
		return fmt.Errorf("%s isn't there.", from) //nolint:staticcheck // printed as it is
	}

	if _, err := regular(target); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(target.Host), 0o755); err != nil {
		return err
	}

	return os.Rename(source.Host, target.Host)
}

// errNothingToRemove is the message for "mount remove" without paths.
var errNothingToRemove = errors.New("Usage: lpod APP mount remove PATH... --json") //nolint:staticcheck // printed as it is

// Remove removes the files at paths, for "lpod APP mount remove PATH...
// --json", and says which were there. Every path is checked first, so a
// wrong one removes nothing, and one that's gone already is fine.
func (f Files) Remove(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errNothingToRemove
	}

	var there []resolved

	for _, path := range paths {
		file, err := f.resolve(path, true)
		if err != nil {
			return nil, err
		}

		exists, err := regular(file)
		if err != nil {
			return nil, err
		}

		if exists {
			there = append(there, file)
		}
	}

	removed := []string{}

	for _, file := range there {
		if err := os.Remove(file.Host); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, err
		}

		removed = append(removed, file.Path)
	}

	return removed, nil
}
