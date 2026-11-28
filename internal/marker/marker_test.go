package marker

import "testing"

func TestFindReturnsTheFirstLineWithThePrefix(t *testing.T) {
	content := []byte("# Written by lpod.\n#  lpod-timer: no\n# lpod-timer: {\"a\":1}\r\n# lpod-timer: {\"a\":2}\n")

	if got := Find(content, "# lpod-timer: "); got != `{"a":1}` {
		t.Errorf("got %q", got)
	}

	if got := Find(content, "# lpod-routes: "); got != "" {
		t.Errorf("got %q, want nothing", got)
	}
}
