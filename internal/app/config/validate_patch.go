package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/rawbytes"
	yamlv3 "gopkg.in/yaml.v3"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
)

func ValidatePatchedYAML(baseConfigPath string, patchYAML []byte) error {
	if strings.TrimSpace(string(patchYAML)) == "" {
		return fault.New(configkit.ErrorCodeInvalid, "patch YAML must not be empty")
	}
	patchDoc, err := parseDocument(patchYAML)
	if err != nil {
		return err
	}
	if dups := duplicateKeys(patchDoc.root, ""); len(dups) > 0 {
		return positionProblems(patchDoc, errors.Join(dups...))
	}
	if scalars := scalarProblems(patchDoc.root, ""); len(scalars) > 0 {
		return positionProblems(patchDoc, errors.Join(scalars...))
	}
	var baseBytes []byte
	if strings.TrimSpace(baseConfigPath) != "" {
		baseBytes, err = os.ReadFile(baseConfigPath)
		if err != nil {
			return fmt.Errorf("read base config: %w", err)
		}
	} else {
		def := Default()
		baseBytes, err = Marshal(&def)
		if err != nil {
			return fmt.Errorf("marshal default config: %w", err)
		}
	}

	baseMap, err := readLayer(rawbytes.Provider(baseBytes), yaml.Parser())
	if err != nil {
		return malformedDocument(fault.Wrap(configkit.ErrorCodeMalformed, "invalid base config YAML", err))
	}
	patchMap, err := readLayer(rawbytes.Provider(patchYAML), yaml.Parser())
	if err != nil {
		return malformedDocument(fault.Wrap(configkit.ErrorCodeMalformed, "invalid patch YAML", err))
	}
	mergedMap := mergeFile(baseMap, patchMap, "")
	mergedBytes, err := yamlv3.Marshal(mergedMap)
	if err != nil {
		return fault.Wrap(configkit.ErrorCodeInvalid, "encode merged config YAML", err)
	}

	doc, err := parseDocument(mergedBytes)
	if err != nil {
		return err
	}
	version, err := doc.version()
	if err != nil {
		return err
	}
	if err := checkVersion(version); err != nil {
		return positionProblems(doc, err)
	}
	cfg, err := decode(doc)
	if err != nil {
		return err
	}
	if err := checkVersion(cfg.Version); err != nil {
		return positionProblems(doc, err)
	}
	deriveDefaults(cfg)
	build, err := capability.CurrentBuild()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := validateLoaded(cfg, doc, build.Profile()); err != nil {
		return positionProblems(doc, err)
	}
	if strings.TrimSpace(baseConfigPath) != "" {
		if err := loadPersonaSouls(cfg, baseConfigPath); err != nil {
			return positionProblems(doc, err)
		}
	}
	return nil
}
