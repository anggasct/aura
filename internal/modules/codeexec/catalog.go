package codeexec

import (
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "interpreter"

	operationInstall = "interpreter.install"
	operationList    = "interpreter.list"
	operationRemove  = "interpreter.remove"
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func runtimeParam() operation.Param {
	return operation.Param{
		Name:     "runtime",
		Kind:     operation.KindEnum,
		Required: true,
		Position: 1,
		Summary:  "interpreter runtime name",
		Enum: []operation.EnumValue{
			{Value: "python"},
			{Value: "javascript"},
			{Value: "go"},
		},
	}
}

func Catalog() operation.Catalog {
	caps := []string{CapabilityName}
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage pinned code interpreter runtimes",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:                   operationInstall,
				Summary:              "Install a pinned interpreter runtime from a local archive",
				Description:          "Installs a pinned code interpreter runtime from a local .tar.gz archive whose SHA-256 matches the binary manifest.",
				Exposure:             operation.ExposureHost,
				Risk:                 operation.RiskChange,
				Commit:               operation.CommitNone,
				RequiredCapabilities: caps,
				Params: []operation.Param{
					runtimeParam(),
					{
						Name:     "archive",
						Kind:     operation.KindPath,
						Required: true,
						Summary:  "path to the local .tar.gz archive",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "runtime", "version", "note"),
			},
			{
				ID:                   operationList,
				Summary:              "Show each runtime, its pinned version, and its state",
				Description:          "Lists every manifest interpreter runtime with its pinned version, verification state, reason, archive name, and SHA-256.",
				Exposure:             operation.ExposureAgent,
				Risk:                 operation.RiskRead,
				Commit:               operation.CommitNone,
				RequiredCapabilities: caps,
				Output:               fieldsOutput(operation.OutputTable, "runtime", "version", "state", "reason", "archive", "sha256"),
			},
			{
				ID:                   operationRemove,
				Summary:              "Remove an installed interpreter runtime",
				Description:          "Previews or removes every installed version and interrupted install directory of a code interpreter runtime.",
				Exposure:             operation.ExposureHost,
				Risk:                 operation.RiskDestructive,
				Commit:               operation.CommitNone,
				Preview:              true,
				Confirmation:         operation.ConfirmPreviewUntilApply,
				RequiredCapabilities: caps,
				Params: []operation.Param{
					runtimeParam(),
				},
				Output: fieldsOutput(operation.OutputRecord, "runtime", "versions", "interrupted_installs"),
			},
		},
	}
}
