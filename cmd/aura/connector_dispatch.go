package main

import (
	"context"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"
	_ "time/tzdata"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	caldavconn "github.com/anggasct/aura/plugins/caldav/connector"
	carddavconn "github.com/anggasct/aura/plugins/carddav/connector"
	githubconn "github.com/anggasct/aura/plugins/github/connector"
	gmailconn "github.com/anggasct/aura/plugins/gmail/connector"
	gcalconn "github.com/anggasct/aura/plugins/google-calendar/connector"
	gcontactsconn "github.com/anggasct/aura/plugins/google-contacts/connector"
	gdriveconn "github.com/anggasct/aura/plugins/google-drive/connector"
	gsheetsconn "github.com/anggasct/aura/plugins/google-sheets/connector"
	gtasksconn "github.com/anggasct/aura/plugins/google-tasks/connector"
)

func isConnectorDispatch(args []string) bool {
	return len(args) >= 3 && args[1] == "connector"
}

func runBuiltInConnector(args []string) int {
	if err := verifyConnectorSandbox(); err != nil {
		_, _ = os.Stderr.WriteString("aura connector: " + err.Error() + "\n")
		return 2
	}
	if len(args) == 0 {
		_, _ = os.Stderr.WriteString("aura connector: missing connector id\n")
		return 2
	}
	handler, code := buildConnectorHandler(args[0], args[1:])
	if code != 0 {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := wire.Serve(ctx, os.Stdin, os.Stdout, handler); err != nil {
		return 1
	}
	return 0
}

func buildConnectorHandler(id string, args []string) (handler wire.Handler, code int) {
	switch id {
	case "gmail":
		return gmailconn.New(), 0
	case "google-calendar":
		return gcalconn.New(), 0
	case "google-drive":
		return gdriveconn.New(), 0
	case "google-sheets":
		return gsheetsconn.New(), 0
	case "google-contacts":
		return gcontactsconn.New(), 0
	case "google-tasks":
		return gtasksconn.New(), 0
	case "github":
		return githubconn.New(), 0
	case "caldav":
		fs := flag.NewFlagSet("aura-connector-caldav", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		baseURL := fs.String("base-url", "", "")
		if err := fs.Parse(args); err != nil {
			return nil, 2
		}
		svc, err := caldavconn.New(*baseURL)
		if err != nil {
			return nil, 2
		}
		return svc, 0
	case "carddav":
		fs := flag.NewFlagSet("aura-connector-carddav", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		baseURL := fs.String("base-url", "", "")
		if err := fs.Parse(args); err != nil {
			return nil, 2
		}
		svc, err := carddavconn.New(*baseURL)
		if err != nil {
			return nil, 2
		}
		return svc, 0
	default:
		_, _ = os.Stderr.WriteString("aura connector: unknown connector id\n")
		return nil, 2
	}
}
