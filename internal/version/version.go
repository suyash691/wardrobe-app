// Package version carries build metadata injected with -ldflags at build
// time (see Makefile and Dockerfile).
package version

var (
	// Version is the git tag or short sha.
	Version = "dev"
	// Commit is the full git sha.
	Commit = "unknown"
	// BuildTime is RFC 3339 UTC.
	BuildTime = "unknown"
)
