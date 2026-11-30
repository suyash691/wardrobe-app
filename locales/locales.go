// Package locales embeds the translation files. One JSON file per language,
// named by BCP 47 tag (en.json, de.json, pt-BR.json). en.json is the source
// of truth; CI fails if any other file is missing a key or has an extra one.
package locales

import "embed"

// FS holds every *.json locale file.
//
//go:embed *.json
var FS embed.FS
