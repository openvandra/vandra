package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin/plugincheck"
)

// checkPlugin is vandra plugin check: it tries an agent plugin on its own,
// with no Node.
func checkPlugin(args []string, out io.Writer) error {
	fl := flag.NewFlagSet("plugin check", flag.ContinueOnError)
	o := plugincheck.Options{}
	fl.StringVar(&o.Dir, "dir", "", "directory the plugin keeps its files in; a temporary one if empty")
	fl.StringVar(&o.Cwd, "cwd", "", "directory the agent works in; a temporary one if empty")
	fl.StringVar(&o.Prompt, "prompt", "Reply with a short greeting and use no tools.", "what each turn is sent")
	fl.DurationVar(&o.Timeout, "timeout", 5*time.Minute, "how long a turn may take")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if o.Argv = fl.Args(); len(o.Argv) == 0 || o.Prompt == "" || o.Timeout <= 0 {
		return errors.New(pluginUsage)
	}
	// As a Node does before it starts any agent.
	app.ClearAgentEnv()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return plugincheck.Run(ctx, o, out)
}
