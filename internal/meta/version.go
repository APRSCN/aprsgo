package meta

import "strings"

import "runtime/debug"

// Version identifies the server build in handshakes and monitoring output
var Version string

// ServerText is the server greeting without the comment prefix
var ServerText string

func init() {
	info, _ := debug.ReadBuildInfo()
	Version = resolveVersion(Version, info)
	ServerText = ENName + " " + Version + "/" + Codename
}

// Direct go build and go install invocations can supply module or VCS metadata.
// Source archives without either keep an explicit development marker.
func resolveVersion(version string, info *debug.BuildInfo) string {
	if version == "" && info != nil {
		version = info.Main.Version
	}
	if version == "" || version == "(devel)" {
		return developmentVersion(info)
	}
	if len(version) > 1 && version[0] == 'v' && version[1] >= '0' && version[1] <= '9' {
		return version[1:]
	}
	return version
}

func developmentVersion(info *debug.BuildInfo) string {
	if info == nil {
		return "dev"
	}
	var version strings.Builder
	version.WriteString("dev")
	var dirty bool
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			if setting.Value != "" {
				version.WriteString("-" + setting.Value[:min(12, len(setting.Value))])
			}
		case "vcs.modified":
			dirty = setting.Value == "true"
		}
	}
	if dirty {
		version.WriteString("-dirty")
	}
	return version.String()
}
