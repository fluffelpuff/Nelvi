package main

import (
	"context"
	"fmt"
	"nelvi.host/internal/commands"
	"nelvi.host/internal/ui"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	args := os.Args[1:]
	// --version and --help are commands as well as standard flags.
	if len(args) == 1 && (args[0] == "--version" || args[0] == "--help") {
		args = []string{args[0]}
	}
	req, err := commands.Parse(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Nelvi Go host: "+err.Error())
		os.Exit(2)
	}
	stdinInfo, _ := os.Stdin.Stat()
	interactive := stdinInfo != nil && stdinInfo.Mode()&os.ModeCharDevice != 0 && os.Getenv("TERM") != "dumb"
	if req.Name == "update" && req.Action == "" && len(req.Instances) == 0 && req.BuildMode == "" && req.Edition == "" && req.Origin == "" && req.WorkspacePort == 0 && req.ConsumerPort == 0 && req.ComposePort == 0 && !req.Confirm && !req.JSON && !req.Plain && interactive {
		if err := ui.RunUpdate(ctx, req.Lang); err != nil {
			fmt.Fprintln(os.Stderr, "Nelvi update: "+err.Error())
			os.Exit(4)
		}
		return
	}
	if req.Name == "install" && req.Action == "" && req.Instance == "" && req.Organization == "" && req.Origin == "" && !req.Compose && !req.JSON && req.BuildMode == "" && req.Edition == "" && req.WorkspacePort == 0 && req.ConsumerPort == 0 && req.ComposePort == 0 && !req.Confirm && !req.Plain && interactive {
		if err := ui.RunInstall(ctx, req); err != nil {
			fmt.Fprintln(os.Stderr, "Nelvi install: "+err.Error())
			os.Exit(4)
		}
		return
	}
	if req.Name == "" && req.BuildMode == "" && req.Edition == "" && req.WorkspacePort == 0 && req.ConsumerPort == 0 && req.ComposePort == 0 && !req.Plain && interactive {
		if err := ui.Run(ctx, req); err != nil {
			fmt.Fprintln(os.Stderr, "Nelvi Go menu: "+err.Error())
			os.Exit(4)
		}
		return
	}
	if req.Name == "" {
		req.Name = "help"
	}
	res, runErr := (commands.Registry{}).Execute(ctx, req)
	if runErr != nil {
		fmt.Fprintln(os.Stderr, commands.Encode(res, req))
	} else {
		fmt.Println(commands.Encode(res, req))
	}
	os.Exit(commands.ExitCode(res, runErr))
}
