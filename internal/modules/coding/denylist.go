package coding

import (
	"path"
	"strings"
)

var deniedSegments = map[string]struct{}{
	".git":     {},
	"secrets":  {},
	".secrets": {},
	"secret":   {},
	".secret":  {},
	".ssh":     {},
	".gnupg":   {},
	".aws":     {},
	".kube":    {},
	".docker":  {},
	".npm":     {},
}

var deniedExtensions = map[string]struct{}{
	".pem":      {},
	".key":      {},
	".p8":       {},
	".p12":      {},
	".pfx":      {},
	".jks":      {},
	".keystore": {},
	".kdbx":     {},
	".pkcs8":    {},
	".ppk":      {},
	".age":      {},
	".gpg":      {},
	".asc":      {},
}

var deniedBasenames = map[string]struct{}{
	".env":             {},
	".envrc":           {},
	"id_rsa":           {},
	"id_ed25519":       {},
	"id_ecdsa":         {},
	"id_dsa":           {},
	"master.key":       {},
	".netrc":           {},
	"_netrc":           {},
	".npmrc":           {},
	".yarnrc":          {},
	".yarnrc.yml":      {},
	".pypirc":          {},
	".dockercfg":       {},
	".htpasswd":        {},
	".pgpass":          {},
	".my.cnf":          {},
	".git-credentials": {},
	".gitconfig":       {},
	"credentials":      {},
	"kubeconfig":       {},
	"terraform.tfvars": {},
	"vault.yml":        {},
	"vault.yaml":       {},
	"secrets.yml":      {},
	"secrets.yaml":     {},
}

var deniedBasenamePrefixes = []string{
	".env.",
	".envrc.",
	"id_rsa.",
	"id_ed25519.",
	"id_ecdsa.",
	"id_dsa.",
	"credentials.",
	"kubeconfig.",
	"terraform.tfvars.",
}

var deniedBasenameGlobs = []string{
	"*credentials*.json",
	"*secret*.json",
	"*secret*.yaml",
	"*secret*.yml",
	"*secret*.toml",
	"service-account*.json",
	"serviceaccount*.json",
	"*.tfstate",
	"*.tfstate.*",
}

func NormalizePath(raw string, allowDot bool) (string, error) {
	if raw == "" {
		if allowDot {
			return ".", nil
		}
		return "", errorf(ErrorCodeInvalidArgument, "path must not be empty")
	}
	if strings.ContainsRune(raw, 0) {
		return "", errorf(ErrorCodePolicyDenied, "path contains a NUL byte")
	}
	if strings.ContainsRune(raw, '\\') {
		return "", errorf(ErrorCodePolicyDenied, "path must use forward slashes")
	}
	if strings.HasPrefix(raw, "/") || (len(raw) >= 2 && raw[1] == ':') {
		return "", errorf(ErrorCodePolicyDenied, "path must be relative to the repository")
	}
	if strings.HasPrefix(raw, ":") {
		return "", errorf(ErrorCodeInvalidArgument, "path must not start with a pathspec prefix")
	}
	for segment := range strings.SplitSeq(raw, "/") {
		if segment == ".." {
			return "", errorf(ErrorCodePolicyDenied, "path traversal is not allowed")
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", errorf(ErrorCodePolicyDenied, "path traversal is not allowed")
	}
	if cleaned == "." && !allowDot {
		return "", errorf(ErrorCodeInvalidArgument, "path must name a file inside the repository")
	}
	return cleaned, nil
}

func IsDeniedPath(relPath string) bool {
	if relPath == "" || relPath == "." {
		return false
	}
	cleaned := path.Clean(relPath)
	if cleaned == "." || cleaned == "" {
		return false
	}
	for segment := range strings.SplitSeq(cleaned, "/") {
		lower := strings.ToLower(segment)
		if _, ok := deniedSegments[lower]; ok {
			return true
		}
	}
	base := strings.ToLower(path.Base(cleaned))
	if _, ok := deniedBasenames[base]; ok {
		return true
	}
	for _, prefix := range deniedBasenamePrefixes {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	ext := strings.ToLower(path.Ext(base))
	if _, ok := deniedExtensions[ext]; ok {
		return true
	}
	for _, glob := range deniedBasenameGlobs {
		if matched, err := path.Match(glob, base); err == nil && matched {
			return true
		}
	}
	return false
}
