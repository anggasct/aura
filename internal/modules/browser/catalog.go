package browser

import (
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "browser"

	operationStatus  = "browser.status"
	operationInstall = "browser.install"
	operationRemove  = "browser.remove"
	operationClose   = "browser.close"

	maxRuntimeIDBytes = 64
)

func recordOutput(names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: operation.OutputRecord, Fields: fields}
}

func Catalog() operation.Catalog {
	caps := []string{CapabilityName}
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Manage pinned headless browser runtime and active browser sessions",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:                   operationStatus,
				Summary:              "Show browser runtime verification and session status",
				Description:          "Reports capability availability, pinned runtime install and verification state, pin staleness, and active browser session status.",
				Exposure:             operation.ExposureAgent,
				Risk:                 operation.RiskRead,
				Commit:               operation.CommitNone,
				RequiredCapabilities: caps,
				Output: recordOutput(
					"capability_active", "runtime_id", "installed_version",
					"verified", "pin_age_days", "pin_stale", "active_session", "queue_depth",
				),
			},
			{
				ID:                   operationInstall,
				Summary:              "Install the pinned headless browser runtime",
				Description:          "Installs and SHA-256 verifies the pinned chrome-headless-shell .zip runtime from Google Chrome for Testing or a local --archive file.",
				Exposure:             operation.ExposureOwner,
				Risk:                 operation.RiskChange,
				Commit:               operation.CommitExternalIdempotent,
				LongRunning:          true,
				RequiredCapabilities: caps,
				Params: []operation.Param{
					{
						Name:     "archive",
						Kind:     operation.KindPath,
						Surfaces: []operation.Surface{operation.SurfaceCLI},
						Summary:  "optional path to a local chrome-headless-shell .zip archive",
					},
					{
						Name:      "id",
						Kind:      operation.KindString,
						MaxLength: maxRuntimeIDBytes,
						Summary:   "browser runtime id (defaults to chrome-headless-shell)",
					},
				},
				Output: recordOutput("id", "version", "sha256", "tree_sha256", "verified"),
			},
			{
				ID:                   operationRemove,
				Summary:              "Remove an installed pinned browser runtime",
				Description:          "Previews or removes the installed pinned headless browser runtime bundle.",
				Exposure:             operation.ExposureHost,
				Risk:                 operation.RiskDestructive,
				Commit:               operation.CommitNone,
				Preview:              true,
				Confirmation:         operation.ConfirmPreviewUntilApply,
				RequiredCapabilities: caps,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						MaxLength: maxRuntimeIDBytes,
						Summary:   "browser runtime id (defaults to chrome-headless-shell)",
					},
				},
				Output: recordOutput("id", "version", "removed"),
			},
			{
				ID:                   operationClose,
				Summary:              "Close the active ephemeral browser session",
				Description:          "Cancels and terminates the matching active browser session lease and deletes its private temporary state.",
				Exposure:             operation.ExposureAgent,
				Risk:                 operation.RiskChange,
				Commit:               operation.CommitExternalIdempotent,
				RequiredCapabilities: caps,
				Output:               recordOutput("closed", "previous_session"),
			},
		},
	}
}
