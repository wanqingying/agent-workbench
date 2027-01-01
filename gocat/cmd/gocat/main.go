package main

import (
	"context"
	"errors"
	"fmt"
	"gocat/internal/lifecycle"
	"gocat/internal/memory/command"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

type module func(context.Context) error

var modules = map[string]module{"memory": command.Serve}

func main() {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "status" || args[0] == "logs") {
		if err := report(args, os.Stdout); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	if len(args) > 0 && args[0] == "version" {
		info, _ := debug.ReadBuildInfo()
		fmt.Println("gocat", info.Main.Version, info.GoVersion)
		return
	}
	if len(args) > 0 && args[0] == "memory" {
		args = args[1:]
		if len(args) == 0 || args[0] != "serve" {
			os.Args = append([]string{os.Args[0]}, args...)
			command.CLI()
			return
		}
		args = []string{"serve", "memory"}
	}
	if len(args) == 0 || args[0] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: gocat serve <module...> | status [module] | logs [module] | memory <command> | version")
		os.Exit(2)
	}
	names := args[1:]
	if len(names) == 0 {
		names = strings.FieldsFunc(os.Getenv("GOCAT_MODULES"), func(r rune) bool { return r == ',' || r == ' ' })
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := serve(ctx, names, modules)
	stop()
	if err != nil {
		os.Exit(1)
	}
}

func serve(ctx context.Context, names []string, available map[string]module) error {
	if len(names) == 0 {
		log.Print("specify modules or GOCAT_MODULES")
		return errors.New("no modules")
	}
	selected := make(map[string]module)
	for _, name := range names {
		if available[name] == nil || selected[name] != nil {
			log.Printf("unknown or duplicate module: %q", name)
			return errors.New("invalid module")
		}
		selected[name] = available[name]
	}
	j, err := startJournal()
	if err != nil {
		log.Printf("module journal unavailable: %v", err)
		j = &journal{}
	}
	defer j.lock.Release()
	results := make(chan error, len(selected))
	for name, run := range selected {
		j.record(name, "starting", nil)
		go func() {
			err := supervise(ctx, name, run, j, time.Second)
			if err != nil {
				j.record(name, "failed", err)
			} else {
				j.record(name, "stopped", nil)
			}
			results <- err
		}()
	}
	var errs []error
	for range selected {
		errs = append(errs, <-results)
	}
	return errors.Join(errs...)
}

// Only retry errors after readiness. Invalid configuration and duplicate
// launches must return immediately rather than taking over a later start.
func supervise(ctx context.Context, name string, run module, j *journal, delay time.Duration) error {
	for retries := 0; ; retries++ {
		var ready atomic.Bool
		child, cancel := context.WithCancel(ctx)
		child = lifecycle.WithHealth(child, func(err error) { j.health(name, err) })
		err := run(lifecycle.WithReady(child, func() { ready.Store(true); j.record(name, "running", nil) }))
		cancel()
		if err == nil || !ready.Load() || ctx.Err() != nil || retries >= 3 {
			return err
		}
		j.record(name, "retrying", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay << retries):
		}
		j.record(name, "starting", nil)
	}
}
