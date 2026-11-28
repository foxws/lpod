// Package ondemand reads the on-demand settings of an application, which
// "lpod APP ondemand enable" stores on the "# lpod-ondemand:" line of the
// socket it writes.
package ondemand

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/foxws/lpod/internal/marker"
)

// prefix starts the line of the socket with the settings.
const prefix = "# lpod-ondemand: "

// Settings are what "lpod APP ondemand enable" was given. Only what the
// commands in Go read so far is here.
type Settings struct {
	// Port is the port the socket listens on, on the host.
	Port int `json:"port"`
	// Listen is the address it listens on, or nil for every address.
	Listen *string `json:"listen"`
}

// SocketPath is the socket on-demand writes for the application app, in
// the unit directory dir (systemd.UnitDir).
func SocketPath(dir, app string) string {
	return filepath.Join(dir, app+"-ondemand.socket")
}

// Read returns the on-demand settings of the application app, or nil when
// on-demand is off: there's no socket, or it has no settings.
func Read(dir, app string) (*Settings, error) {
	line, err := marker.Read(SocketPath(dir, app), prefix)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && line == "") {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	var settings Settings
	if err := json.Unmarshal([]byte(line), &settings); err != nil {
		return nil, err
	}

	return &settings, nil
}
