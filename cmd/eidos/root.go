package main

import (
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
)

// version is set at build time via -ldflags '-X main.version=...'. Release
// builds inject the release version; other builds leave it empty, and
// cliVersion takes the version from the build info instead.
var version string

// cliVersion returns the version reported by --version and the MCP server.
func cliVersion() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	return versionFromBuildInfo(info, ok)
}

// versionFromBuildInfo returns the module version the Go toolchain recorded.
// That is the tag for `go install ...@v1.2.3`, and a version derived from the
// commit for a build in a git checkout. The "v" is dropped to match release
// builds.
func versionFromBuildInfo(info *debug.BuildInfo, ok bool) string {
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "eidos",
		Short:         "Eidos generates Terraform providers from OpenAPI specifications",
		Long:          "Eidos is a generator that turns OpenAPI specifications into Terraform provider code using the Terraform Plugin Framework.",
		Version:       cliVersion(),
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	root.AddCommand(newGenerateCmd())
	root.AddCommand(newGenerateConfigCmd())
	root.AddCommand(newMCPCmd())
	root.AddCommand(newAPICmd())

	return root
}

var rootCmd = newRootCmd()
