package secret

import (
	"path/filepath"
	"regexp"
	"strings"
)

const (
	envScheme   = "env://"
	fileScheme  = "file://"
	vaultScheme = "vault://"
)

var (
	envNamePattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	vaultNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
)

func ValidEnvName(name string) bool {
	return envNamePattern.MatchString(name)
}

func ValidVaultName(name string) bool {
	return vaultNamePattern.MatchString(name)
}

type Ref struct {
	text string
}

func ParseRef(text string) (Ref, error) {
	switch {
	case text == "":
		return Ref{}, nil
	case strings.HasPrefix(text, envScheme):
		if !envNamePattern.MatchString(strings.TrimPrefix(text, envScheme)) {
			return Ref{}, Errorf(ErrorCodeScopeViolation, "env:// secret reference must be a valid environment variable name")
		}
	case strings.HasPrefix(text, fileScheme):
		path := strings.TrimPrefix(text, fileScheme)
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return Ref{}, Errorf(ErrorCodeScopeViolation, "file:// secret reference must be an absolute, clean path")
		}
	case strings.HasPrefix(text, vaultScheme):
		if !vaultNamePattern.MatchString(strings.TrimPrefix(text, vaultScheme)) {
			return Ref{}, Errorf(ErrorCodeScopeViolation, "vault:// secret reference must be a valid vault secret name")
		}
	default:
		return Ref{}, Errorf(ErrorCodeScopeViolation, "secret reference must be empty or use the env://, file://, or vault:// scheme")
	}
	return Ref{text: text}, nil
}

func (r Ref) String() string {
	return r.text
}

func (r Ref) IsZero() bool {
	return r.text == ""
}

func (r Ref) VaultName() (string, bool) {
	return strings.CutPrefix(r.text, vaultScheme)
}

func (r Ref) Reference() Reference {
	if name, isEnv := strings.CutPrefix(r.text, envScheme); isEnv {
		return Reference{Env: name}
	}
	if path, isFile := strings.CutPrefix(r.text, fileScheme); isFile {
		return Reference{File: path}
	}
	if name, isVault := strings.CutPrefix(r.text, vaultScheme); isVault {
		return Reference{Vault: name}
	}
	return Reference{}
}

func (r Ref) MarshalText() ([]byte, error) {
	return []byte(r.text), nil
}

func (r *Ref) UnmarshalText(text []byte) error {
	parsed, err := ParseRef(string(text))
	if err != nil {
		return err
	}
	*r = parsed
	return nil
}
