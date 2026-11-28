package names

import (
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	for _, name := range []string{"demo", "demo-data", "systemd-demo_app.1", "shop@2", "444444444444", strings.Repeat("a", 253)} {
		if err := Valid(name); err != nil {
			t.Errorf("Valid(%q) = %v", name, err)
		}
	}

	for _, name := range []string{"", "-rf", "--all", "../demo", "a/b", ".hidden", "a b", "a\nb", strings.Repeat("a", 254)} {
		if err := Valid(name); err == nil || err.Error() != "Invalid name: "+name+"." {
			t.Errorf("Valid(%q) = %v, want it refused", name, err)
		}
	}
}

func TestValidSecret(t *testing.T) {
	if !ValidSecret("db-password.v2_x") || ValidSecret("db@2") || ValidSecret("--all") || ValidSecret("../db") {
		t.Error("got the wrong secret names")
	}
}
