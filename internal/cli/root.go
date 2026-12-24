package cli

import (
	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/app"
)

func NewRootCommand() *cobra.Command {
	gf := &app.GlobalFlags{}
	root := &cobra.Command{
		Use:           "aura",
		Short:         "Self-hosted personal AI agent",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	pf := root.PersistentFlags()
	pf.StringVar(&gf.ConfigPath, "config", "", "path to config.yaml")
	pf.StringVar(&gf.LogLevel, "log-level", "info", "log level (debug, info, warn, error)")
	pf.StringVar(&gf.LogFormat, "log-format", "text", "log format (text, json)")
	pf.BoolVar(&gf.SafeMode, "safe-mode", false, "boot ignoring SQLite config overlay for break-glass recovery")
	pf.Int64Var(&gf.AstralIPCFD, "astral-ipc-fd", -1, "inherited pipe descriptor for local desktop bridge bootstrap")
	_ = pf.MarkHidden("astral-ipc-fd")

	app.MountCommands(root, gf)
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return app.NewUsageError(err)
	})
	return root
}
