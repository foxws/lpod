package mounts

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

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
	// Relative is the path below the mount's folder, which every change
	// goes through an os.Root of that folder with.
	Relative string
}

// resolve finds the file on the host that path, inside the container, is.
// It refuses a path that isn't absolute and clean, isn't under one of the
// container's bind mounts or is a mount itself, or goes through a symlink
// on the host below the mount's folder. That check gives a clear message,
// while os.Root (root) is what keeps every change inside the folder. A
// read-only mount (ro) is only read-only for the container, so lpod
// changes files in it as in any other: that's the safer way to give a
// container its config, since it can't plant a symlink there.
func (f Files) resolve(path string) (resolved, error) {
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

	return resolved{Path: path, Host: filepath.Join(bind.Source, relative), Bind: *bind, Relative: relative}, nil
}

// root opens the mount's folder of file, so that what's done with it never
// leaves that folder, even when the container swaps a folder in it for a
// symlink after resolve looked: os.Root refuses a path that resolves
// outside it, on each call.
func root(file resolved) (*os.Root, error) {
	return os.OpenRoot(file.Bind.Source)
}

// regular says whether the file is there, and refuses one that's a folder
// or anything but a plain file.
func regular(dir *os.Root, file resolved) (bool, error) {
	info, err := dir.Lstat(file.Relative)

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
	file, err := f.resolve(path)
	if err != nil {
		return nil, err
	}

	dir, err := root(file)
	if err != nil {
		return nil, err
	}

	defer func() { _ = dir.Close() }()

	exists, err := regular(dir, file)
	if err != nil || !exists {
		return nil, err
	}

	// It's checked again once it's open, since the container may have put
	// something else there in between, and opened with O_NONBLOCK and
	// O_NOFOLLOW, so a FIFO never keeps lpod waiting...
	opened, err := dir.OpenFile(file.Relative, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("%s isn't a file.", file.Path) //nolint:staticcheck // printed as it is
	}

	defer func() { _ = opened.Close() }()

	if info, err := opened.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a file.", file.Path) //nolint:staticcheck // printed as it is
	}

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
// --stdin --json", with the folders it needs: through a new file next to
// it that replaces it, so the container never reads half of one. A file
// that's there keeps its mode, without write for others, and a new one is
// readable by everyone.
func (f Files) Write(path string, r io.Reader) (contract.MountedFile, error) {
	file, err := f.resolve(path)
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

	dir, err := root(file)
	if err != nil {
		return contract.MountedFile{}, err
	}

	defer func() { _ = dir.Close() }()

	exists, err := regular(dir, file)
	if err != nil {
		return contract.MountedFile{}, err
	}

	mode := os.FileMode(0o644)

	// A file that's there keeps its mode, but never one that lets others
	// write it, since the container may have set it...
	if exists {
		if info, err := dir.Lstat(file.Relative); err == nil {
			mode = info.Mode().Perm() &^ 0o022
		}
	}

	if err := dir.MkdirAll(filepath.Dir(file.Relative), 0o755); err != nil {
		return contract.MountedFile{}, err
	}

	// The temporary file has a name nobody can guess, and is created new
	// (O_EXCL), so it's never one the container put there...
	random := make([]byte, 8)
	_, _ = rand.Read(random)
	temporary := filepath.Join(filepath.Dir(file.Relative), "."+filepath.Base(file.Relative)+"."+hex.EncodeToString(random)+".lpod-new")

	out, err := dir.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return contract.MountedFile{}, err
	}

	_, err = out.Write(content)
	if err == nil {
		err = out.Chmod(mode)
	}

	if closeErr := out.Close(); err == nil {
		err = closeErr
	}

	if err == nil {
		err = dir.Rename(temporary, file.Relative)
	}

	if err != nil {
		_ = dir.Remove(temporary)

		return contract.MountedFile{}, err
	}

	return contract.MountedFile{Path: file.Path, Host: file.Host}, nil
}

// Rename moves the file at from to to, for "lpod APP mount rename FROM TO
// --json", replacing a file that's there. Both are in the same mount, so
// the rename is one step, which the container sees all at once.
func (f Files) Rename(from, to string) error {
	source, err := f.resolve(from)
	if err != nil {
		return err
	}

	target, err := f.resolve(to)
	if err != nil {
		return err
	}

	if source.Bind != target.Bind {
		return fmt.Errorf("%s and %s are in different mounts.", from, to) //nolint:staticcheck // printed as it is
	}

	dir, err := root(source)
	if err != nil {
		return err
	}

	defer func() { _ = dir.Close() }()

	exists, err := regular(dir, source)
	if err != nil {
		return err
	}

	if !exists {
		return fmt.Errorf("%s isn't there.", from) //nolint:staticcheck // printed as it is
	}

	if _, err := regular(dir, target); err != nil {
		return err
	}

	if err := dir.MkdirAll(filepath.Dir(target.Relative), 0o755); err != nil {
		return err
	}

	return dir.Rename(source.Relative, target.Relative)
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

	seen := map[string]bool{}

	for _, path := range paths {
		file, err := f.resolve(path)
		if err != nil {
			return nil, err
		}

		dir, err := root(file)
		if err != nil {
			return nil, err
		}

		exists, err := regular(dir, file)
		_ = dir.Close()

		if err != nil {
			return nil, err
		}

		if exists && !seen[file.Path] {
			seen[file.Path] = true
			there = append(there, file)
		}
	}

	removed := []string{}

	for _, file := range there {
		dir, err := root(file)
		if err != nil {
			return removed, err
		}

		err = dir.Remove(file.Relative)
		_ = dir.Close()

		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, err
		}

		removed = append(removed, file.Path)
	}

	return removed, nil
}
