package commands

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chasebank87/PourOver/internal/tui"
	"github.com/spf13/cobra"
)

func TestTUICmd_PassesConfigFlag(t *testing.T) {
	var got tui.Options
	prev := runTUI
	runTUI = func(opts tui.Options) error {
		got = opts
		return nil
	}
	t.Cleanup(func() { runTUI = prev })

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"tui"}, ""},
		{[]string{"--config", "/tmp/custom/pourover.lua", "tui"}, "/tmp/custom/pourover.lua"},
		{[]string{"--config", "~/cfg/pourover.lua", "tui"}, filepath.Join(home, "cfg/pourover.lua")},
	}
	for _, tc := range cases {
		got = tui.Options{ConfigPath: "unset"}
		root := &cobra.Command{Use: "pourover"}
		root.PersistentFlags().String("config", "", "")
		root.AddCommand(NewTUICmd())
		root.SetArgs(tc.args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if got.ConfigPath != tc.want {
			t.Fatalf("%v: ConfigPath = %q, want %q", tc.args, got.ConfigPath, tc.want)
		}
	}
}
