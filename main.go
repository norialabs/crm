package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/task"

	"app/bootstrap"
	"app/logging"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "serve:background" {
		if err := runBackground(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "health" {
		_ = os.Setenv("OTEL_SDK_DISABLED", "true")
	}

	defer logging.CloseOpenObserve()
	laravel.Run(bootstrap.Options())
}

func runBackground(args []string) error {
	defer logging.CloseOpenObserve()
	flags := flag.NewFlagSet("serve:background", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "serve:background runs the queue worker and scheduler")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	if err := config.ReadEnv(config.Root()).Export(); err != nil {
		return err
	}
	app, err := laravel.New(bootstrap.Options())
	if err != nil {
		return err
	}
	defer app.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	run := func(ctx context.Context, args ...string) error {
		err := app.Call(ctx, console.New(nil, os.Stdout, os.Stderr), args...)
		if ctx.Err() != nil {
			return nil
		}
		if err == nil {
			return fmt.Errorf("%s stopped unexpectedly", args[0])
		}
		return err
	}
	return task.Run(ctx, func(ctx context.Context) error {
		return run(ctx, "queue:work", "--concurrency", "4")
	}, func(ctx context.Context) error {
		return run(ctx, "schedule:loop")
	})
}
