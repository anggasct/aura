package operation_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/platform/clikit"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
)

type cliRig struct {
	rig  *operationtest.Rig
	root *cobra.Command
}

func newCLIRig(t *testing.T) *cliRig {
	t.Helper()
	rig := operationtest.NewRig(t, nil)
	open := func(_ *cobra.Command, _ *operation.Descriptor, run func(ctx context.Context, invoker operation.Invoker) error) error {
		return run(t.Context(), rig.Registry)
	}
	commands, err := operation.Commands([]operation.Catalog{operationtest.Catalog()}, open)
	if err != nil {
		t.Fatalf("Commands: %v", err)
	}
	root := &cobra.Command{Use: "aura", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(commands...)
	return &cliRig{rig: rig, root: root}
}

func (c *cliRig) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	c.root.SetOut(&out)
	c.root.SetErr(&out)
	c.root.SetArgs(args)
	err := c.root.ExecuteContext(t.Context())
	return out.String(), err
}

func TestCommandsGenerateTheTreeFromTheDescriptors(t *testing.T) {
	cli := newCLIRig(t)
	group, _, err := cli.root.Find([]string{"stub"})
	if err != nil || group.Name() != "stub" {
		t.Fatalf("Find(stub) = %v, %v", group, err)
	}
	var verbs []string
	for _, command := range group.Commands() {
		verbs = append(verbs, command.Name())
		if command.Annotations[operation.AnnotationOperation] == "" {
			t.Errorf("command %s has no operation annotation", command.Name())
		}
	}
	slices.Sort(verbs)
	want := []string{"change", "delete", "external", "fresh", "grant", "host", "idempotent", "notice", "owner-only", "read"}
	if !slices.Equal(verbs, want) {
		t.Fatalf("stub verbs = %v, want %v", verbs, want)
	}
}

func TestCommandsRejectAnIdThatIsBothACommandAndAGroup(t *testing.T) {
	catalog := operationtest.Catalog()
	nested := catalog.Descriptors[0]
	nested.ID = operationtest.Read + ".more"
	catalog.Descriptors = append(catalog.Descriptors, nested)
	open := func(*cobra.Command, *operation.Descriptor, func(context.Context, operation.Invoker) error) error {
		return nil
	}
	_, err := operation.Commands([]operation.Catalog{catalog}, open)
	if !fault.HasCode(err, operation.ErrorCodeInvalid) {
		t.Fatalf("Commands = %v, want operation_invalid", err)
	}
}

func TestCommandsBuildFromCopiedDescriptors(t *testing.T) {
	catalog := operationtest.Catalog()
	opened := ""
	open := func(_ *cobra.Command, descriptor *operation.Descriptor, run func(context.Context, operation.Invoker) error) error {
		opened = descriptor.Summary
		return nil
	}
	commands, err := operation.Commands([]operation.Catalog{catalog}, open)
	if err != nil {
		t.Fatalf("Commands: %v", err)
	}
	catalog.Descriptors[0].Summary = "changed after the tree was built"
	root := &cobra.Command{Use: "aura", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(commands...)
	root.SetArgs([]string{"stub", "read", "x"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if opened != operationtest.DefaultNote {
		t.Fatalf("the command saw the summary %q, want the copy taken at build time", opened)
	}
}

func TestOperationCommandOutput(t *testing.T) {
	t.Run("a record prints key value lines", func(t *testing.T) {
		out, err := newCLIRig(t).run(t, "stub", "read", "alpha")
		if err != nil || out != "done: true\noperation: stub.read\n" {
			t.Fatalf("output = %q, err = %v", out, err)
		}
	})
	t.Run("json prints the data object", func(t *testing.T) {
		out, err := newCLIRig(t).run(t, "stub", "read", "alpha", "--json")
		if err != nil || out != "{\n  \"done\": true,\n  \"operation\": \"stub.read\"\n}\n" {
			t.Fatalf("output = %q, err = %v", out, err)
		}
	})
	t.Run("a missing required parameter is a usage error", func(t *testing.T) {
		_, err := newCLIRig(t).run(t, "stub", "read")
		if !clikit.IsUsageError(err) {
			t.Fatalf("err = %v, want a usage error", err)
		}
	})
	t.Run("an unknown flag is a usage error", func(t *testing.T) {
		_, err := newCLIRig(t).run(t, "stub", "read", "alpha", "--nope")
		if err == nil {
			t.Fatal("an unknown flag was accepted")
		}
	})
}

func TestDestructiveCommandPreviewsUntilApplied(t *testing.T) {
	cli := newCLIRig(t)
	out, err := cli.run(t, "stub", "delete", "alpha")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !strings.Contains(out, "subject: alpha") || !strings.Contains(out, "cannot be undone") {
		t.Fatalf("preview output = %q", out)
	}
	if n, err := cli.rig.Stubs.Ledger(t.Context(), operationtest.Delete); err != nil || n != 0 {
		t.Fatalf("ledger after a preview = %d, %v, want 0", n, err)
	}
	if out, err = cli.run(t, "stub", "delete", "alpha", "--apply"); err != nil || !strings.Contains(out, "done: true") {
		t.Fatalf("apply output = %q, err = %v", out, err)
	}
	if n, err := cli.rig.Stubs.Ledger(t.Context(), operationtest.Delete); err != nil || n != 1 {
		t.Fatalf("ledger after the apply = %d, %v, want 1", n, err)
	}
}

func TestTrustGrantCommandRunsDirectly(t *testing.T) {
	cli := newCLIRig(t)
	if _, err := cli.run(t, "stub", "grant", "alpha"); err != nil {
		t.Fatalf("grant: %v", err)
	}
	if n, err := cli.rig.Stubs.Ledger(t.Context(), operationtest.Grant); err != nil || n != 1 {
		t.Fatalf("ledger = %d, %v, want 1", n, err)
	}
	if cli.rig.Stubs.Previews() != 0 {
		t.Fatalf("a trust grant on the CLI ran its previewer %d times", cli.rig.Stubs.Previews())
	}
}

func TestACommandFailurePrintsItsCodeAndOneSafeSentence(t *testing.T) {
	cases := []struct {
		name string
		fail error
		want string
	}{
		{name: "a refused path with an OS error underneath", fail: fault.Wrap(operation.ErrorCodePolicyDenied, "the path is a symbolic link", fault.Wrap(operation.ErrorCodeFailed, "inner", errors.New("too many levels of symbolic links"))), want: "policy_denied: the path is a symbolic link"},
		{name: "an unavailable source with a driver error underneath", fail: fault.Wrap(operation.ErrorCodeSourceUnavailable, "the attachment is not available", errors.New("open artifact art-nope: sql: no rows in result set")), want: "source_unavailable: the attachment is not available"},
		{name: "a raw error", fail: errors.New("open /etc/shadow: permission denied sk-live-secret"), want: "operation_failed"},
		{name: "a module code", fail: operation.Fail(command.ErrorCodeFailed, errors.New("database path /var/lib/aura/x.db is locked")), want: "operation_failed: command_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cli := newCLIRig(t)
			cli.rig.Stubs.FailWith(operationtest.Read, tc.fail)

			_, err := cli.run(t, "stub", "read", "alpha")

			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want exactly %q", err, tc.want)
			}
			if !fault.HasCode(err, operation.ErrorCodeFailed) && !fault.HasCode(err, operation.ErrorCodePolicyDenied) && !fault.HasCode(err, operation.ErrorCodeSourceUnavailable) {
				t.Errorf("error %v no longer carries its code for a caller", err)
			}
		})
	}
}

func TestSecretFlagReadsFromFileAndNeverExposesValueFlag(t *testing.T) {
	var seenCode string
	catalog := operation.Catalog{
		Group: operation.Group{Name: "auth", Summary: "manage auth"},
		Descriptors: []operation.Descriptor{{
			ID:          "auth.login",
			Summary:     "authenticate with a code",
			Description: "Authenticate a target using a one-time authorization code.",
			Exposure:    operation.ExposureHost,
			Risk:        operation.RiskTrustGrant,
			Commit:      operation.CommitNone,
			Params: []operation.Param{
				{Name: "id", Kind: operation.KindString, Position: 1, Required: true, Summary: "target id"},
				{Name: "code", Kind: operation.KindString, Secret: true, Summary: "authorization code"},
			},
			Output: operation.Output{
				Kind:   operation.OutputRecord,
				Fields: []operation.OutputField{{Name: "id"}},
			},
		}},
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		Catalogs: []operation.Catalog{catalog},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return []operation.Binding{{
				ID: "auth.login",
				Handle: func(_ context.Context, call *operation.Call) (operation.Result, error) {
					var input struct {
						ID   string `json:"id"`
						Code string `json:"code"`
					}
					if err := call.Decode(&input); err != nil {
						return operation.Result{}, err
					}
					seenCode = input.Code
					return operation.JSONResult(map[string]any{"id": input.ID})
				},
			}}
		},
	})
	open := func(_ *cobra.Command, _ *operation.Descriptor, run func(ctx context.Context, invoker operation.Invoker) error) error {
		return run(t.Context(), rig.Registry)
	}
	commands, err := operation.Commands([]operation.Catalog{catalog}, open)
	if err != nil {
		t.Fatalf("Commands: %v", err)
	}
	cmd := &cobra.Command{Use: "aura", SilenceUsage: true, SilenceErrors: true}
	cmd.AddCommand(commands...)
	secretFile := filepath.Join(t.TempDir(), "code.txt")
	if err := os.WriteFile(secretFile, []byte("secret-code-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"auth", "login", "demo", "--code-file", secretFile})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("Execute(--code-file): %v", err)
	}
	if seenCode != "secret-code-123" {
		t.Fatalf("code = %q, want secret-code-123", seenCode)
	}
	cmd.SetArgs([]string{"auth", "login", "demo", "--code", "leaked"})
	if err := cmd.ExecuteContext(t.Context()); err == nil {
		t.Fatal("--code flag unexpectedly accepted")
	}
}

func TestSecretParamCollidingWithSiblingFileParamIsRejected(t *testing.T) {
	catalog := operation.Catalog{
		Group: operation.Group{Name: "auth", Summary: "manage auth"},
		Descriptors: []operation.Descriptor{{
			ID:          "auth.login",
			Summary:     "authenticate with a code",
			Description: "Authenticate a target using a code.",
			Exposure:    operation.ExposureHost,
			Risk:        operation.RiskTrustGrant,
			Commit:      operation.CommitNone,
			Params: []operation.Param{
				{Name: "code", Kind: operation.KindString, Secret: true, Summary: "authorization code"},
				{Name: "code_file", Kind: operation.KindString, Summary: "colliding parameter"},
			},
			Output: operation.Output{
				Kind:   operation.OutputRecord,
				Fields: []operation.OutputField{{Name: "id"}},
			},
		}},
	}
	if err := operation.ValidateCatalogs([]operation.Catalog{catalog}); !fault.HasCode(err, operation.ErrorCodeInvalid) {
		t.Fatalf("ValidateCatalogs = %v, want %s", err, operation.ErrorCodeInvalid)
	}
}

func TestGroupCommandRejectsUnknownSubcommandAndPrintsHelpWithoutArgs(t *testing.T) {
	cli := newCLIRig(t)
	help, err := cli.run(t, "stub")
	if err != nil {
		t.Fatalf("stub help error = %v", err)
	}
	if !strings.Contains(help, "Available Commands:") {
		t.Fatalf("stub help = %q, want Available Commands", help)
	}
	if _, err := cli.run(t, "stub", "bogus", "arg"); !clikit.IsUsageError(err) {
		t.Fatalf("stub bogus error = %v, want usage error", err)
	}
}
