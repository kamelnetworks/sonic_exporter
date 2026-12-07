package main

import (
	"runtime"
	"runtime/debug"
	"strings"
)

var (
	// Version and GitHash are set through -ldflags by the Makefile. The
	// defaults are intentionally obvious so that an unstamped build is easy
	// to recognize in the exported metric.
	Version = "(devel)"
	GitHash = "(no hash)"
)

type BuildInfo struct {
	version        string
	gitHash        string
	goVersion      string
	promLibVersion string
	nodeLibVersion string
}

// normalizeVersion removes the leading "v" that git tags conventionally use.
// sonic-package-manager package versions are SemVer without that prefix.
func normalizeVersion(version string) string {
	return strings.TrimPrefix(strings.TrimSpace(version), "v")
}

func getBuildInfo() BuildInfo {
	info, ok := debug.ReadBuildInfo()

	version := Version
	gitHash := GitHash

	if ok && (version == "" || version == "(devel)") {
		mod := &info.Main
		if mod.Replace != nil {
			mod = mod.Replace
		}
		if mod.Version != "" && mod.Version != "(devel)" {
			version = mod.Version
		}
	}

	if ok && (gitHash == "" || gitHash == "(no hash)") {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				gitHash = setting.Value
				if len(gitHash) > 12 {
					gitHash = gitHash[:12]
				}
				break
			}
		}
	}

	bi := BuildInfo{
		version:        normalizeVersion(version),
		gitHash:        gitHash,
		goVersion:      runtime.Version(),
		promLibVersion: "(unknown)",
		nodeLibVersion: "(unknown)",
	}
	if ok {
		for _, d := range info.Deps {
			if d.Path == "github.com/prometheus/client_golang" {
				bi.promLibVersion = d.Version
			}
			if d.Path == "github.com/prometheus/node_exporter" {
				bi.nodeLibVersion = d.Version
			}
		}
	}
	return bi
}
