// Package media contains the browser assets embedded in the macOS executable.
package media

import "embed"

//go:embed static/index.html static/app.js static/style.css
var Assets embed.FS
