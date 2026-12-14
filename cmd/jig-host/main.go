// jig-host is the opt-in, local workflow service for the Crush integration.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"jig/host"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("jig-host", flag.ContinueOnError)
	dir := flags.String("dir", "", "workspace directory")
	state := flags.String("state", "", "private host state directory")
	socket := flags.String("crush", "", "private Crush socket")
	workflow := flags.String("workflow", "", "Jig workflow JSON file")
	commands := flags.String("commands", "", "trusted JSON array of command argv lists")
	edit := flags.String("edit", "", "authorized workspace file to edit")
	interactive := flags.Bool("interactive", false, "require one-time approval for commands and edits")
	writer := flags.String("writer", "", "workflow agent node allowed to edit the file")
	if err := flags.Parse(args); err != nil {
		return errors.New("invalid host arguments")
	}
	if flags.NArg() != 0 || *dir == "" || *state == "" || *socket == "" || *workflow == "" {
		flags.Usage()
		return errors.New("missing host arguments")
	}
	if (*edit == "") != (*writer == "") {
		return errors.New("host arguments -edit and -writer must be provided together")
	}
	definition, err := os.ReadFile(*workflow)
	if err != nil {
		return errors.New("cannot read workflow")
	}
	var allow [][]string
	if *commands != "" {
		data, err := os.ReadFile(*commands)
		if err != nil || json.Unmarshal(data, &allow) != nil {
			return errors.New("invalid command policy")
		}
	}
	if err = os.MkdirAll(*state, 0700); err != nil {
		return errors.New("cannot create private state directory")
	}
	if err = host.ServeInteractive(ctx, *dir, *state, *socket, definition, allow, *edit, *writer, *interactive); err != nil {
		return errors.New("host unavailable: check binding, private sockets, workflow and capabilities")
	}
	return nil
}
