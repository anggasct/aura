package capability

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
)

type Profile string

const (
	ProfileCore         Profile = "core"
	ProfileExecLinux    Profile = "exec-linux"
	ProfileBrowserLinux Profile = "browser-linux"
	ProfileNativeLinux  Profile = "native-linux"
)

var (
	buildProfile      string
	buildCapabilities string
)

type Build struct {
	profile      Profile
	capabilities []string
	goos         string
}

func DefaultProfile(goos string) Profile {
	if goos == "linux" {
		return ProfileNativeLinux
	}
	return ProfileCore
}

func DefaultBuild(goos string) (Build, error) {
	profile := DefaultProfile(goos)
	reg, err := BuiltinRegistry()
	if err != nil {
		return Build{}, err
	}
	defs := reg.Definitions()
	compiled := make([]string, 0, len(defs))
	for _, def := range defs {
		if slices.Contains(def.Profiles, profile) {
			compiled = append(compiled, def.Name)
		}
	}
	return NewBuild(string(profile), compiled, goos)
}

func CurrentBuild() (Build, error) {
	if buildProfile == "" && buildCapabilities == "" {
		return DefaultBuild(runtime.GOOS)
	}
	profile := buildProfile
	if profile == "" {
		profile = string(DefaultProfile(runtime.GOOS))
	}
	return ParseBuild(profile, buildCapabilities, runtime.GOOS)
}

func ParseBuild(profile, capabilities, goos string) (Build, error) {
	var compiled []string
	if capabilities != "" {
		compiled = strings.Split(capabilities, ",")
	}
	return NewBuild(profile, compiled, goos)
}

func NewBuild(profile string, capabilities []string, goos string) (Build, error) {
	var problems []error
	p := Profile(profile)
	if !p.Valid() {
		problems = append(problems, newError(ErrorCodeProfileInvalid, "", fmt.Sprintf("unsupported build profile %q", profile)))
	}
	if goos == "" {
		problems = append(problems, newError(ErrorCodeProfileInvalid, "", "build operating system is empty"))
	}
	if p.requiresLinux() && goos != "linux" {
		problems = append(problems, newError(ErrorCodeCapabilityUnavailable, "", fmt.Sprintf("%q requires Linux", p)))
	}

	compiled := slices.Clone(capabilities)
	seen := make(map[string]struct{}, len(compiled))
	for _, name := range compiled {
		if name == "" || strings.TrimSpace(name) != name || !namePattern.MatchString(name) {
			problems = append(problems, newError(ErrorCodeProfileInvalid, name, "compiled capability name is invalid"))
			continue
		}
		if _, ok := seen[name]; ok {
			problems = append(problems, newError(ErrorCodeProfileInvalid, name, "compiled capability is duplicated"))
		}
		seen[name] = struct{}{}
	}
	if err := errors.Join(problems...); err != nil {
		return Build{}, err
	}
	slices.Sort(compiled)

	return Build{profile: p, capabilities: compiled, goos: goos}, nil
}

func SupportedProfiles() []Profile {
	return []Profile{ProfileCore, ProfileExecLinux, ProfileBrowserLinux, ProfileNativeLinux}
}

func (p Profile) Valid() bool {
	return slices.Contains(SupportedProfiles(), p)
}

func (p Profile) requiresLinux() bool {
	return p == ProfileExecLinux || p == ProfileBrowserLinux || p == ProfileNativeLinux
}

func (b Build) Profile() Profile {
	return b.profile
}

func (b Build) CompiledCapabilities() []string {
	return slices.Clone(b.capabilities)
}

func (b Build) GOOS() string {
	return b.goos
}
