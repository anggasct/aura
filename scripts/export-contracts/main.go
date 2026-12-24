package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/app"
	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/operation"
)

const defaultContractFile = "testdata/golden/app-contracts.json"

type contractManifest struct {
	SchemaVersion          int                               `json:"schema_version"`
	Operations             []operationContract               `json:"operations"`
	RESTEndpoints          []appchannel.RESTEndpointContract `json:"rest_endpoints"`
	WSFrames               appchannel.WSFramesContract       `json:"ws_frames"`
	ApprovalResolveActions []string                          `json:"approval_resolve_actions"`
	ErrorCodes             []string                          `json:"error_codes"`
	SurfaceIA              appconfig.SurfaceIA               `json:"surface_ia"`
}

type operationContract struct {
	ID            string          `json:"id"`
	Group         string          `json:"group"`
	Exposure      string          `json:"exposure"`
	Risk          string          `json:"risk"`
	Preview       bool            `json:"preview"`
	Confirmation  string          `json:"confirmation"`
	FreshApproval bool            `json:"fresh_approval"`
	Surfaces      []string        `json:"surfaces"`
	Params        []paramContract `json:"params"`
	Output        outputContract  `json:"output"`
}

type paramContract struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Required  bool     `json:"required"`
	Surfaces  []string `json:"surfaces,omitempty"`
	Enum      []string `json:"enum,omitempty"`
	MinLength int      `json:"min_length,omitempty"`
	MaxLength int      `json:"max_length,omitempty"`
	Minimum   *int64   `json:"minimum,omitempty"`
	Maximum   *int64   `json:"maximum,omitempty"`
}

type outputContract struct {
	Kind   string   `json:"kind"`
	Fields []string `json:"fields,omitempty"`
	Header []string `json:"header,omitempty"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("export-contracts", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "verify contract manifest matches golden file")
	write := flags.Bool("write", false, "write contract manifest to golden file")
	file := flags.String("file", defaultContractFile, "path to golden contract manifest")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "export-contracts: unexpected arguments %q\n", flags.Args())
		return 2
	}
	if *check && *write {
		_, _ = fmt.Fprintln(stderr, "export-contracts: -check and -write cannot be used together")
		return 2
	}

	rendered, err := renderManifest()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "export-contracts: %v\n", err)
		return 1
	}

	switch {
	case *write:
		if err := writeFileRooted(*file, rendered); err != nil {
			_, _ = fmt.Fprintf(stderr, "export-contracts: %v\n", err)
			return 1
		}
		return 0
	case *check:
		expected, err := readFileRooted(*file)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "export-contracts: %v\n", err)
			return 1
		}
		if diff := compareBytes(rendered, expected, *file); diff != "" {
			_, _ = fmt.Fprintln(stdout, diff)
			return 1
		}
		return 0
	default:
		_, _ = stdout.Write(rendered)
		return 0
	}
}

func renderManifest() ([]byte, error) {
	catalogs := app.OperationCatalogs()
	ops := make([]operationContract, 0, 256)
	for i := range catalogs {
		for j := range catalogs[i].Descriptors {
			ops = append(ops, buildOperationContract(&catalogs[i].Descriptors[j]))
		}
	}
	slices.SortFunc(ops, func(a, b operationContract) int {
		return strings.Compare(a.ID, b.ID)
	})

	manifest := contractManifest{
		SchemaVersion:          1,
		Operations:             ops,
		RESTEndpoints:          appchannel.ContractRESTEndpoints(),
		WSFrames:               appchannel.ContractWSFrames(),
		ApprovalResolveActions: appchannel.ContractApprovalResolveActions(),
		ErrorCodes:             appchannel.ContractErrorCodes(),
		SurfaceIA:              appconfig.SurfaceIAContract(),
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal contract manifest: %w", err)
	}
	return append(encoded, '\n'), nil
}

func buildOperationContract(d *operation.Descriptor) operationContract {
	group, _, _ := strings.Cut(d.ID, ".")
	surfaces := resolveEffectiveSurfaces(d)
	params := make([]paramContract, 0, len(d.Params))
	for i := range d.Params {
		p := &d.Params[i]
		pc := paramContract{
			Name:      p.Name,
			Kind:      string(p.Kind),
			Required:  p.Required,
			MinLength: p.MinLength,
			MaxLength: p.MaxLength,
			Minimum:   p.Minimum,
			Maximum:   p.Maximum,
		}
		if len(p.Surfaces) > 0 {
			pc.Surfaces = make([]string, 0, len(p.Surfaces))
			for _, sf := range p.Surfaces {
				pc.Surfaces = append(pc.Surfaces, string(sf))
			}
			slices.Sort(pc.Surfaces)
		}
		if len(p.Enum) > 0 {
			pc.Enum = make([]string, 0, len(p.Enum))
			for _, ev := range p.Enum {
				pc.Enum = append(pc.Enum, ev.Value)
			}
			slices.Sort(pc.Enum)
		}
		params = append(params, pc)
	}
	slices.SortFunc(params, func(a, b paramContract) int {
		return strings.Compare(a.Name, b.Name)
	})

	outFields := make([]string, 0, len(d.Output.Fields))
	for _, f := range d.Output.Fields {
		outFields = append(outFields, f.Name)
	}
	outHeader := make([]string, 0, len(d.Output.Header))
	for _, h := range d.Output.Header {
		outHeader = append(outHeader, h.Name)
	}

	return operationContract{
		ID:            d.ID,
		Group:         group,
		Exposure:      string(d.Exposure),
		Risk:          string(d.Risk),
		Preview:       d.Preview,
		Confirmation:  string(d.Confirmation),
		FreshApproval: d.FreshApproval,
		Surfaces:      surfaces,
		Params:        params,
		Output: outputContract{
			Kind:   string(d.Output.Kind),
			Fields: outFields,
			Header: outHeader,
		},
	}
}

func resolveEffectiveSurfaces(d *operation.Descriptor) []string {
	raw := d.Surfaces
	if len(raw) == 0 {
		switch d.Exposure {
		case operation.ExposureAgent:
			raw = []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat, operation.SurfaceAgent}
		case operation.ExposureOwner:
			raw = []operation.Surface{operation.SurfaceCLI, operation.SurfaceChat}
		default:
			raw = []operation.Surface{operation.SurfaceCLI}
		}
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		out = append(out, string(s))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func compareBytes(got, want []byte, file string) string {
	if bytes.Equal(got, want) {
		return ""
	}
	gotLines := strings.Split(string(got), "\n")
	wantLines := strings.Split(string(want), "\n")
	limit := min(len(gotLines), len(wantLines))
	for i := range limit {
		if gotLines[i] != wantLines[i] {
			return fmt.Sprintf("contract-check: %s differs at line %d:\n  got:  %s\n  want: %s\nrun `make update-contracts` to regenerate", file, i+1, gotLines[i], wantLines[i])
		}
	}
	return fmt.Sprintf("contract-check: %s length differs (got %d lines, want %d lines); run `make update-contracts` to regenerate", file, len(gotLines), len(wantLines))
}

func readFileRooted(target string) ([]byte, error) {
	clean := filepath.Clean(target)
	root, err := os.OpenRoot(filepath.Dir(clean))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", target, err)
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(filepath.Base(clean))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", target, err)
	}
	return data, nil
}

func writeFileRooted(target string, data []byte) error {
	clean := filepath.Clean(target)
	dir := filepath.Dir(clean)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", target, err)
	}
	defer func() { _ = root.Close() }()
	if err := root.WriteFile(filepath.Base(clean), data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	return nil
}
