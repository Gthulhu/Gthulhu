// Package version holds the Gthulhu version stamped into the binary at build time.
package version

// Version is the release version without a leading "v" (for example "1.5.0"), the branch
// name for an image built from a branch, or "git describe" output for a local build. Set it with
// -ldflags "-X github.com/Gthulhu/api/pkg/version.Version=...".
var Version = "dev"
