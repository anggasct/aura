package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/app"
)

func commandLeaves(root *cobra.Command) (generated, handWritten []string) {
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		children := cmd.Commands()
		if len(children) == 0 && cmd != root {
			path := strings.TrimPrefix(cmd.CommandPath(), root.Name()+" ")
			if app.IsOperationCommand(cmd) {
				generated = append(generated, path)
			} else {
				handWritten = append(handWritten, path)
			}
			return
		}
		for _, child := range children {
			if child.Name() == "help" || child.Name() == "completion" {
				continue
			}
			walk(child)
		}
	}
	walk(root)
	slices.Sort(generated)
	slices.Sort(handWritten)
	return generated, handWritten
}

func TestCLICommandsComeFromTheRegistry(t *testing.T) {
	generated, handWritten := commandLeaves(NewRootCommand())
	if len(handWritten) > 0 {
		t.Fatalf("hand-written commands remain outside the operation registry: %v", handWritten)
	}
	if len(generated) == 0 {
		t.Fatal("no leaf command of the root is generated from an operation")
	}
}

func TestCronCommandsAreAllGenerated(t *testing.T) {
	generated, _ := commandLeaves(NewRootCommand())
	want := []string{"cron add", "cron confirm", "cron delete", "cron list", "cron pause", "cron resume", "cron run-now", "cron runs", "cron test", "cron update"}
	var got []string
	for _, name := range generated {
		if strings.HasPrefix(name, "cron ") {
			got = append(got, name)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("generated cron commands = %v, want %v", got, want)
	}
}
