package applications

import (
	"bufio"
	"context"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/foxws/lpod/internal/names"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/timers"
)

// RemoveOptions are the flags of "lpod APP remove": the data of the
// application to remove with it, when no other application uses it.
type RemoveOptions struct {
	Volumes bool
	Images  bool
	Secrets bool
}

// Owned is what an application uses that no other application does, which
// "lpod APP remove" removes with it when asked.
type Owned struct {
	Volumes []string
	Images  []string
	Secrets []string
}

// imagePattern is an image reference lpod removes, which can't be an
// option.
var imagePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,511}$`)

// Remover removes applications.
type Remover struct {
	Editor
	// Timers removes the application's timers first.
	Timers timers.Machine
	// Suspend removes the units and the state of the application's suspend
	// (suspend.Machine), when it's not nil.
	Suspend interface {
		Remove(ctx context.Context, app string) error
	}
	// Dirs are where Quadlet reads drop-ins from (quadlet.SearchDirs).
	Dirs []string
}

// Remove stops the application app and removes its Quadlets, for "lpod
// APP remove --json", and with options, the volumes, images and secrets no
// other application uses (see OwnedBy). Its timers and suspend go first, while their
// containers' drop-ins are still known. An application installed with
// "podman quadlet install --application" is removed as a whole, and a
// Quadlet installed on its own by its file name. A volume, image or secret
// that Podman won't remove, such as one a container still uses, stays.
func (r Remover) Remove(ctx context.Context, app Resolved, all []podman.Quadlet, options RemoveOptions) error {
	owned := OwnedBy(app.Name, quadlet.Load(all, r.Dirs))

	ctx, cancel := context.WithTimeout(ctx, editTimeout)
	defer cancel()

	if err := r.Timers.Remove(ctx, app.Name, app.Quadlets); err != nil {
		return err
	}

	if r.Suspend != nil {
		if err := r.Suspend.Remove(ctx, app.Name); err != nil {
			return err
		}
	}

	installed, standalone := false, []string{}

	for _, quadlet := range app.Quadlets {
		if quadlet.App != "" {
			installed = true
		} else {
			standalone = append(standalone, quadlet.Name)
		}
	}

	if installed {
		if _, err := r.Podman.Run(ctx, r.Podman.Binary, "quadlet", "rm", "--force", "--recursive", "--", app.Name); err != nil {
			return err
		}
	}

	if len(standalone) > 0 {
		if _, err := r.Podman.Run(ctx, r.Podman.Binary, append([]string{"quadlet", "rm", "--force", "--"}, standalone...)...); err != nil {
			return err
		}
	}

	for _, removal := range []struct {
		wanted bool
		kind   string
		names  []string
	}{{options.Volumes, "volume", owned.Volumes}, {options.Images, "image", owned.Images}, {options.Secrets, "secret", owned.Secrets}} {
		if !removal.wanted {
			continue
		}

		for _, name := range removal.names {
			if removal.kind == "image" {
				_ = r.Podman.RemoveImage(ctx, name)
			} else {
				_ = r.Podman.Remove(ctx, removal.kind, name)
			}
		}
	}

	return nil
}

// OwnedBy is what the application app's Quadlets among units use that no
// other application's do: the volumes its .volume Quadlets create and its
// containers mount by name, its containers' images that come from a
// registry, and their secrets. Only plain names count, so none can be an
// option or a path.
//
// What the other applications use is read twice: as Quadlet reads it, drop-
// ins included, and as loosely as systemd might, from every line of their
// files with the key, in any section and quoted, since missing one would
// lose its data.
func OwnedBy(app string, units []quadlet.Unit) Owned {
	volumeNames := map[string]string{}
	for _, unit := range units {
		if unit.Ext() == "volume" {
			volumeNames[unit.Name] = unit.ResourceName()
		}
	}

	// A Volume= or Mount= source that's a .volume Quadlet is the volume it
	// creates...
	volumeOf := func(source string) string {
		if name, ok := volumeNames[source]; ok {
			return name
		}

		return source
	}

	var mine Owned
	kept := Owned{}

	for _, unit := range units {
		if unit.Application() == app {
			if unit.Ext() == "volume" {
				mine.Volumes = append(mine.Volumes, unit.ResourceName())
			}

			if unit.Ext() != "container" {
				continue
			}

			for _, volume := range unit.All("Volume") {
				if source, _, _ := strings.Cut(volume, ":"); !strings.HasSuffix(source, ".volume") {
					mine.Volumes = append(mine.Volumes, source)
				}
			}

			for _, mount := range unit.All("Mount") {
				if source, isVolume := mountedVolume(mount); isVolume && !strings.HasSuffix(source, ".volume") {
					mine.Volumes = append(mine.Volumes, source)
				}
			}

			for _, image := range unit.All("Image") {
				if !strings.HasSuffix(image, ".build") && !strings.HasSuffix(image, ".image") {
					mine.Images = append(mine.Images, image)
				}
			}

			for _, secret := range unit.All("Secret") {
				name, _, _ := strings.Cut(secret, ",")
				mine.Secrets = append(mine.Secrets, name)
			}

			continue
		}

		if unit.Ext() == "volume" {
			kept.Volumes = append(kept.Volumes, unit.ResourceName())
		}

		for _, key := range []string{"Volume", "Mount", "Image", "Secret"} {
			values := append(unit.File.LookupAll(unit.Section(), key), looseValues(unit.Path, key)...)

			for _, value := range values {
				value = strings.TrimSpace(value)

				switch key {
				case "Volume":
					source, _, _ := strings.Cut(value, ":")
					kept.Volumes = append(kept.Volumes, volumeOf(source))
				case "Mount":
					for option := range strings.SplitSeq(value, ",") {
						if k, v, ok := strings.Cut(option, "="); ok && (k == "source" || k == "src") {
							kept.Volumes = append(kept.Volumes, volumeOf(v))
						}
					}
				case "Image":
					kept.Images = append(kept.Images, value)
				case "Secret":
					name, _, _ := strings.Cut(value, ",")
					kept.Secrets = append(kept.Secrets, name)
				}
			}
		}
	}

	return Owned{
		Volumes: ownedOnly(mine.Volumes, kept.Volumes, func(name string) bool { return names.Valid(name) == nil }),
		Images:  ownedOnly(mine.Images, kept.Images, imagePattern.MatchString),
		Secrets: ownedOnly(mine.Secrets, kept.Secrets, func(name string) bool { return names.Valid(name) == nil }),
	}
}

// mountedVolume is the source of a Mount= value of type volume, such as
// "type=volume,source=data,target=/data".
func mountedVolume(mount string) (string, bool) {
	isVolume, source := false, ""

	for option := range strings.SplitSeq(mount, ",") {
		key, value, _ := strings.Cut(option, "=")

		switch key {
		case "type":
			isVolume = value == "volume"
		case "source", "src":
			source = value
		}
	}

	return source, isVolume && source != ""
}

// looseValues are the values of every line of the file at path that sets
// key, in any section, with spaces around "=" and quotes around the value,
// as the bash script reads what another application uses.
func looseValues(path, key string) []string {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}

	defer func() { _ = file.Close() }()

	pattern := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(key) + `\s*=\s*(.*)$`)

	var values []string
	lines := bufio.NewScanner(file)

	for lines.Scan() {
		if match := pattern.FindStringSubmatch(lines.Text()); match != nil {
			values = append(values, strings.Trim(strings.TrimSpace(match[1]), `"'`))
		}
	}

	return values
}

// ownedOnly is mine without what's in kept and what plain refuses, sorted,
// once each.
func ownedOnly(mine, kept []string, plain func(string) bool) []string {
	owned := []string{}

	for _, name := range mine {
		if plain(name) && !slices.Contains(kept, name) && !slices.Contains(owned, name) {
			owned = append(owned, name)
		}
	}

	slices.Sort(owned)

	return owned
}
