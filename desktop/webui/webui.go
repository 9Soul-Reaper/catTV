package webui

import "embed"

// FS embeds the entire zero-build web client into the single executable.
//
//go:embed index.html assets
var FS embed.FS
