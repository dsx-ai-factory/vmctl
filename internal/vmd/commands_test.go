package vmd

import "testing"

func TestUsesDaemonSeparatesStatefulAndAdministrativeCommands(t *testing.T) {
	for _, arguments := range [][]string{
		{"list"}, {"ls"}, {"--state-dir", ".state", "start", "node"},
		{"network", "list", "--state-dir=.state"}, {"stack", "up"}, {"shell", "node"},
	} {
		if !UsesDaemon(arguments) {
			t.Errorf("UsesDaemon(%q) = false", arguments)
		}
	}
	for _, arguments := range [][]string{
		{}, {"--help"}, {"setup"}, {"daemon"}, {"doctor"}, {"host", "setup"},
		{"completion", "zsh"}, {"start", "--help"}, {"_tap-open"}, {"unknown"},
	} {
		if UsesDaemon(arguments) {
			t.Errorf("UsesDaemon(%q) = true", arguments)
		}
	}
}
