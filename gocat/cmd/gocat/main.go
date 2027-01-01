package main

import (
	"context"
	"errors"
	"fmt"
	"gocat/internal/memory/command"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
)

type module func(context.Context) error

var modules = map[string]module{"memory": command.Serve}

func main() {
	args := os.Args[1:]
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
		fmt.Fprintln(os.Stderr, "usage: gocat serve <module...> | memory <command> | version")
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
	results := make(chan error, len(selected))
	for name, run := range selected {
		go func() {
			err := run(ctx)
			if err != nil {
				log.Printf("%s stopped: %v", name, err)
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
