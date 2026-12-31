package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"ds-panel/internal/adminpath"
	"ds-panel/internal/install"
)

const adminPathUsage = "usage: ds-panel admin-path [reset | set <path>] [--data <dir>] [--key-file <file>]"

func runAdminPath(ctx context.Context, args []string, stdout io.Writer) error {
	// Support flags either before or after the subcommand/path argument.
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "--") || (strings.HasPrefix(arg, "-") && len(arg) > 1) {
			flagArgs = append(flagArgs, arg)
			if !strings.Contains(arg, "=") && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		posArgs = append(posArgs, arg)
	}

	flags := flag.NewFlagSet("admin-path", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var store install.Store
	flags.StringVar(&store.Data, "data", env("DATA_DIR", "data"), "private data root")
	flags.StringVar(&store.KeyFile, "key-file", env("KEY_FILE", "secrets/root.key"), "separate root key file")
	if err := flags.Parse(flagArgs); err != nil || flags.NArg() != 0 {
		return errors.New(adminPathUsage)
	}

	if len(posArgs) == 0 {
		current, err := store.GetAdminPath(ctx)
		if err != nil {
			return fmt.Errorf("admin-path failed: %w", err)
		}
		_, err = fmt.Fprintln(stdout, current)
		return err
	}

	switch posArgs[0] {
	case "reset":
		if len(posArgs) != 1 {
			return errors.New(adminPathUsage)
		}
		updated, err := store.SetAdminPath(ctx, adminpath.Default)
		if err != nil {
			return fmt.Errorf("admin-path reset failed: %w", err)
		}
		_, err = fmt.Fprintf(stdout, "admin path reset to %s\n", updated)
		return err

	case "set":
		if len(posArgs) != 2 {
			return errors.New(adminPathUsage)
		}
		if _, err := adminpath.Validate(posArgs[1]); err != nil {
			return fmt.Errorf("invalid admin path: %w", err)
		}
		updated, err := store.SetAdminPath(ctx, posArgs[1])
		if err != nil {
			return fmt.Errorf("admin-path set failed: %w", err)
		}
		_, err = fmt.Fprintf(stdout, "admin path updated to %s\n", updated)
		return err

	default:
		return errors.New(adminPathUsage)
	}
}
