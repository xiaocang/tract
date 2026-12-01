// Package dialects embeds the built-in runtime dialect definitions.
//
// A dialect describes one runtime / execution model (core, service, e2e, or a
// project-specific one loaded with --dialect-dir). It never describes a
// programming language or a test framework: those
// live in the external SDK and test runner that produce evidence.
//
// The YAML files are the only source of truth. Adding or tuning a dialect must
// not require touching Go code.
package dialects

import "embed"

// FS holds the built-in dialect YAML files.
//
//go:embed *.yaml
var FS embed.FS
