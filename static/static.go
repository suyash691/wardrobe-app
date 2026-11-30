// Package static embeds CSS, JS, icons and the PWA manifest.
package static

import "embed"

// FS holds every static asset served under /static/.
//
//go:embed app.css app.js sw.js manifest.json icon.svg
var FS embed.FS
