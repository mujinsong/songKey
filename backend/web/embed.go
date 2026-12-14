package web

import "embed"

// AssetsFS embeds the static web UI files under backend/web.
//
//go:embed index.html assets/*
var AssetsFS embed.FS
