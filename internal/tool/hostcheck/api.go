// Package hostcheck owns discovery of the external executables required by VM.
package hostcheck

type Client interface {
	Inspect() []Check
}

type Check struct {
	Name       string
	Executable string
	Required   bool
	Available  bool
	Path       string
}
