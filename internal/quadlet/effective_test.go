package quadlet

import (
	"encoding/json"
	"testing"
)

func TestEffectiveMergesTheDropinsAsQuadletReadsThem(t *testing.T) {
	file, err := Merge("web.container", "[Container]\nImage=web:1\nPublishPort=80:80\nEnvironment=A=1 \\\n  B=2\n# Volume=/srv:/srv\n\n[X-Sablier]\nEnable=false\n", []string{
		"[Container]\nImage = web:2\nPublishPort=\nPublishPort=8080:80\n",
		"not a drop-in",
		"[X-Sablier]\nEnable=true\n[Service]\nRestart=always\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	got, _ := json.Marshal(Effective(file))

	want := `{"Container":{"Environment":["A=1 B=2"],"Image":["web:1","web:2"],"PublishPort":["8080:80"]},"Service":{"Restart":["always"]},"X-Sablier":{"Enable":["false","true"]}}`
	if string(got) != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

func TestMergeRefusesAQuadletThatCantBeParsed(t *testing.T) {
	if _, err := Merge("web.container", "[Container\nImage=web\n", nil); err == nil {
		t.Error("a Quadlet that can't be parsed was merged")
	}
}
