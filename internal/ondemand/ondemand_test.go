package ondemand

import (
	"os"
	"testing"
)

func TestReadIsNilWhenOnDemandIsOff(t *testing.T) {
	dir := t.TempDir()

	if settings, err := Read(dir, "hello"); settings != nil || err != nil {
		t.Errorf("without a socket, got %+v and %v", settings, err)
	}

	if err := os.WriteFile(SocketPath(dir, "hello"), []byte("[Socket]\nListenStream=8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if settings, err := Read(dir, "hello"); settings != nil || err != nil {
		t.Errorf("without settings, got %+v and %v", settings, err)
	}
}

func TestReadReadsTheSettingsOfTheSocket(t *testing.T) {
	dir := t.TempDir()
	content := "# Written by lpod.\n# lpod-ondemand: {\"port\":8080,\"local_port\":18080,\"app_port\":8000,\"listen\":\"127.0.0.1\",\"workers\":[]}\n[Socket]\n"

	if err := os.WriteFile(SocketPath(dir, "hello"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	settings, err := Read(dir, "hello")
	if err != nil || settings == nil || settings.Port != 8080 || settings.Listen == nil || *settings.Listen != "127.0.0.1" {
		t.Errorf("got %+v and %v", settings, err)
	}
}
