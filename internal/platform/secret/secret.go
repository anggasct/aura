package secret

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/anggasct/aura/internal/platform/fault"
)

func withoutPath(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

type ErrorCode string

const (
	ErrorCodeScopeViolation ErrorCode = "secret_scope_violation"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

type VaultLookup func(name string) (string, error)

type vaultResolverHolder struct {
	lookup VaultLookup
}

var defaultVaultResolver atomic.Pointer[vaultResolverHolder]

func RegisterVaultResolver(lookup VaultLookup) func() {
	var next *vaultResolverHolder
	if lookup != nil {
		next = &vaultResolverHolder{lookup: lookup}
	}
	prev := defaultVaultResolver.Swap(next)
	return func() {
		defaultVaultResolver.Store(prev)
	}
}

type Reference struct {
	Env   string
	File  string
	Vault string
}

func (r Reference) IsSet() bool {
	return r.Env != "" || r.File != "" || r.Vault != ""
}

func (r Reference) Resolve() (string, error) {
	var lookup VaultLookup
	if holder := defaultVaultResolver.Load(); holder != nil {
		lookup = holder.lookup
	}
	return r.ResolveWith(lookup)
}

func (r Reference) ResolveWith(lookup VaultLookup) (string, error) {
	sources := 0
	if r.Env != "" {
		sources++
	}
	if r.File != "" {
		sources++
	}
	if r.Vault != "" {
		sources++
	}
	if sources == 0 {
		return "", Errorf(ErrorCodeScopeViolation, "secret reference has no source")
	}
	if sources > 1 {
		return "", Errorf(ErrorCodeScopeViolation, "secret reference has multiple sources")
	}
	switch {
	case r.Env != "":
		value, ok := os.LookupEnv(r.Env)
		if !ok {
			return "", Errorf(ErrorCodeScopeViolation, "secret environment variable %q is unavailable", r.Env)
		}
		return value, nil
	case r.File != "":
		value, err := os.ReadFile(r.File)
		if err != nil {
			return "", Errorf(ErrorCodeScopeViolation, "cannot read secret file %q: %v", filepath.Base(r.File), withoutPath(err))
		}
		secret := strings.TrimRight(string(value), "\r\n")
		if secret == "" {
			return "", Errorf(ErrorCodeScopeViolation, "secret file is empty")
		}
		return secret, nil
	case r.Vault != "":
		if lookup == nil {
			return "", Errorf(ErrorCodeScopeViolation, "vault secret %q is unavailable", r.Vault)
		}
		value, err := lookup(r.Vault)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(value) == "" {
			return "", Errorf(ErrorCodeScopeViolation, "vault secret %q is empty", r.Vault)
		}
		return value, nil
	default:
		return "", Errorf(ErrorCodeScopeViolation, "secret reference has no source")
	}
}

const placeholder = "[redacted]"

type Vault struct {
	mu      sync.RWMutex
	values  map[string]string
	ordered []string
}

func New() *Vault {
	return &Vault{values: make(map[string]string)}
}

func (v *Vault) Set(name, value string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.values[name]; !ok {
		v.ordered = append(v.ordered, name)
	}
	v.values[name] = value
}

func (v *Vault) Delete(name string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.values[name]; !ok {
		return
	}
	delete(v.values, name)
	v.ordered = slices.DeleteFunc(v.ordered, func(existing string) bool {
		return existing == name
	})
}

func (v *Vault) ReplaceMatching(keep func(name string) bool, entries map[string]string) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	nextValues := make(map[string]string, len(v.values)+len(entries))
	nextOrdered := make([]string, 0, len(v.ordered)+len(entries))
	for _, name := range v.ordered {
		if keep != nil && keep(name) {
			nextValues[name] = v.values[name]
			nextOrdered = append(nextOrdered, name)
		}
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		val := entries[name]
		if strings.TrimSpace(val) == "" {
			continue
		}
		if _, exists := nextValues[name]; !exists {
			nextOrdered = append(nextOrdered, name)
		}
		nextValues[name] = val
	}
	v.values = nextValues
	v.ordered = nextOrdered
}

func (v *Vault) Raw(name string) string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.values[name]
}

func (v *Vault) Redact(text string) string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	for _, name := range v.ordered {
		value := v.values[name]
		if value == "" {
			continue
		}
		text = strings.ReplaceAll(text, value, placeholder)
	}
	return text
}

func (v *Vault) Contains(text string) bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	for _, name := range v.ordered {
		value := v.values[name]
		if value == "" {
			continue
		}
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}
