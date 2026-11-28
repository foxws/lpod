package secrets

import (
	"encoding/json"
	"testing"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
)

func TestBuild(t *testing.T) {
	var secrets []podman.Secret
	if err := json.Unmarshal([]byte(`[
		{"Spec": {"Name": "token", "Driver": {"Name": "pass"}}, "UpdatedAt": "2026-10-25T10:00:00.5+01:00"},
		{"Spec": {"Name": "db-password", "Driver": {"Name": "file"}}, "UpdatedAt": "2026-10-25T09:00:00Z"}
	]`), &secrets); err != nil {
		t.Fatal(err)
	}

	units := []quadlet.Unit{
		quadlet.Parse(podman.Quadlet{Name: "shop-app.container", App: "shop"}, "[Container]\nSecret=db-password,type=env,target=DB_PASSWORD\nSecret=shop-key\n"),
		quadlet.Parse(podman.Quadlet{Name: "shop-db.container", App: "shop"}, "[Container]\nSecret=db-password\n"),
		quadlet.Parse(podman.Quadlet{Name: "blog.container"}, "[Container]\nSecret = db-password\nSecret=shop-key\n"),
		// Only a .container's Secret= is a Podman secret...
		quadlet.Parse(podman.Quadlet{Name: "site.build"}, "[Build]\nSecret=id=npm,src=/run/npmrc\n"),
		// Secret= outside [Container] isn't the container's...
		quadlet.Parse(podman.Quadlet{Name: "other.container"}, "[Unit]\nSecret=ghost\n"),
	}

	out, err := json.Marshal(Build(secrets, units))
	if err != nil {
		t.Fatal(err)
	}

	want := `{"contract":1,"secrets":[` +
		`{"name":"db-password","driver":"file","updated_at":"2026-10-25T09:00:00+00:00","used_by":["blog","shop"]},` +
		`{"name":"token","driver":"pass","updated_at":"2026-10-25T09:00:00+00:00","used_by":[]}],` +
		`"missing":[{"name":"shop-key","used_by":["blog","shop"]}]}`

	if string(out) != want {
		t.Errorf("got  %s\nwant %s", out, want)
	}
}

func TestBuildWithoutSecrets(t *testing.T) {
	out, _ := json.Marshal(Build(nil, nil))

	if string(out) != `{"contract":1,"secrets":[],"missing":[]}` {
		t.Errorf("got %s, want empty lists", out)
	}
}
