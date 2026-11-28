package paths

import "testing"

func TestTildeText(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hint := `export PATH="` + home + `/bin:$PATH"`
	cases := []struct{ in, want string }{
		{"", ""},
		{home, "~"},
		{"running from " + home + "/go/bin/pourover", "running from ~/go/bin/pourover"},
		{home + "/Library/Mobile Documents/com~apple~CloudDocs/PourOver", "~/Library/Mobile Documents/com~apple~CloudDocs/PourOver"},
		// Only whole path prefixes: not inside another path or a longer name.
		{"/a" + home + "/b " + home + "x", "/a" + home + "/b " + home + "x"},
		{"at " + home + ": bad", "at ~: bad"},
		// The export PATH hint stays pasteable; text around it is shortened.
		{home + "/x; " + hint + " then " + home + "/y", "~/x; " + hint + " then ~/y"},
		// An unterminated hint is kept to the end.
		{`export PATH="` + home + "/bin", `export PATH="` + home + "/bin"},
		{"/elsewhere/x", "/elsewhere/x"},
	}
	for _, c := range cases {
		if got := TildeText(c.in); got != c.want {
			t.Errorf("TildeText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTildeText_RootHomeUnchanged(t *testing.T) {
	t.Setenv("HOME", "/")
	if got := TildeText("/etc/hosts"); got != "/etc/hosts" {
		t.Fatalf("TildeText with HOME=/ = %q", got)
	}
}
