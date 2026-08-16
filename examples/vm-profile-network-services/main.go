package main

import (
	"embed"

	"github.com/awrenn/vm/pkg/profile"
)

//go:embed profiles
var profiles embed.FS

func main() {
	profile.ServeEmbedded(profiles, "profiles")
}
