package web

import "embed"

// Assets contains the production WebUI build.
//
//go:embed dist
var Assets embed.FS

//go:embed assets/settings-defaults.json
var DefaultSettings []byte

//go:embed assets/shortcut-defaults.json
var DefaultShortcuts []byte
