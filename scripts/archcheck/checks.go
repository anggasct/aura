package main

import (
	"fmt"
	"slices"
	"strings"
)

type groupKind int

const (
	kindExempt groupKind = iota
	kindApp
	kindCLI
	kindPlatform
	kindModule
	kindChannelKit
	kindChannel
	kindPlugin
)

type group struct {
	kind groupKind
	name string
}

var allowedInternalDirs = []string{"app", "channels", "cli", "modules", "nodeclient", "platform"}

const (
	pluginWire     = "internal/modules/plugin/wire"
	pluginInternal = "plugins/internal"
)

func within(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

func segmentAfter(path, root string) string {
	rest := strings.TrimPrefix(path, root+"/")
	name, _, _ := strings.Cut(rest, "/")
	return name
}

func classify(path string) group {
	switch {
	case within(path, "internal/app"):
		return group{kind: kindApp}
	case within(path, "internal/cli"):
		return group{kind: kindCLI}
	case within(path, "internal/platform"):
		return group{kind: kindPlatform}
	case within(path, "internal/modules"):
		return group{kind: kindModule, name: segmentAfter(path, "internal/modules")}
	case within(path, "internal/channels/kit"):
		return group{kind: kindChannelKit}
	case within(path, "internal/channels"):
		return group{kind: kindChannel, name: segmentAfter(path, "internal/channels")}
	case within(path, "plugins"):
		return group{kind: kindPlugin, name: segmentAfter(path, "plugins")}
	default:
		return group{kind: kindExempt}
	}
}

func layerViolation(from, to string) bool {
	source, target := classify(from), classify(to)
	if source.kind == kindCLI {
		return !within(to, "internal/app") && !within(to, "internal/platform/logging")
	}
	if source.kind == kindExempt || source.kind == kindApp {
		return false
	}
	if source.kind == kindPlugin {
		return !within(to, pluginWire) && !within(to, pluginInternal)
	}
	upward := target.kind == kindApp || target.kind == kindCLI || target.kind == kindPlugin
	switch source.kind {
	case kindPlatform:
		return upward || target.kind == kindModule || target.kind == kindChannel || target.kind == kindChannelKit
	case kindModule:
		return upward || target.kind == kindChannel || target.kind == kindChannelKit || (target.kind == kindModule && target.name != source.name)
	case kindChannelKit:
		return upward || target.kind == kindModule || target.kind == kindChannel
	case kindChannel:
		return upward || target.kind == kindModule || (target.kind == kindChannel && target.name != source.name)
	default:
		return false
	}
}

func checkLayers(packages []repoPackage) []string {
	var violations []string
	for _, pkg := range packages {
		for _, imported := range uniqueSorted(pkg.imports) {
			if !layerViolation(pkg.path, imported) {
				continue
			}
			violations = append(violations, fmt.Sprintf("layers: %s imports %s", pkg.path, imported))
		}
	}
	return violations
}

func uniqueSorted(values []string) []string {
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}

type dirEntry struct {
	name  string
	isDir bool
}

func checkLayout(internalEntries map[string][]dirEntry) []string {
	var violations []string
	for _, entry := range internalEntries["internal"] {
		if !entry.isDir {
			violations = append(violations, "layout: file internal/"+entry.name+" is outside a package group")
			continue
		}
		if !slices.Contains(allowedInternalDirs, entry.name) {
			violations = append(violations, "layout: internal/"+entry.name+" is not an allowed top-level directory")
		}
	}
	for _, groupDir := range []string{"internal/platform", "internal/modules", "internal/channels"} {
		for _, entry := range internalEntries[groupDir] {
			if !entry.isDir && strings.HasSuffix(entry.name, ".go") {
				violations = append(violations, "layout: "+groupDir+"/"+entry.name+" sits directly in a group directory")
			}
		}
	}
	return violations
}

func checkStdNames(packages []repoPackage, stdNames map[string]string, importedStd map[string]bool) []string {
	taken := map[string]string{}
	for path := range importedStd {
		taken[stdNames[path]] = path
	}
	var violations []string
	for _, pkg := range packages {
		if pkg.name == "main" {
			continue
		}
		if stdPath, ok := taken[pkg.name]; ok {
			violations = append(violations, fmt.Sprintf("stdnames: %s is named %q like standard library %s", pkg.path, pkg.name, stdPath))
		}
	}
	return violations
}
