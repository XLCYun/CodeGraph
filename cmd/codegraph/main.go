package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/XLCYun/CodeGraph/internal/contract"
)

const usage = "Usage: codegraph build <projectRoot> [--config <file>] [--file <path>]... [--offline] [--trust-workspace] [--timeout <duration>]"
const defaultTimeout = 15 * time.Minute

type options struct {
	root, config   string
	files          []string
	offline        bool
	trustWorkspace bool
	timeout        time.Duration
}

func parse(args []string) (options, *contract.Failure) {
	var o options
	invalid := contract.Fail("invalid_request", usage)
	if len(args) == 0 || args[0] != "build" {
		return o, invalid
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		flag, value, inline := strings.Cut(arg, "=")
		switch {
		case arg == "--offline":
			o.offline = true
		case arg == "--trust-workspace":
			o.trustWorkspace = true
		case flag == "--timeout" || flag == "--config" || flag == "--file":
			if !inline {
				i++
				if i == len(args) || strings.HasPrefix(args[i], "--") {
					return o, invalid
				}
				value = args[i]
			}
			if strings.TrimSpace(value) == "" {
				return o, invalid
			}
			switch flag {
			case "--file":
				o.files = append(o.files, value)
			case "--config":
				if o.config != "" {
					return o, invalid
				}
				o.config = value
			case "--timeout":
				t, err := time.ParseDuration(value)
				if o.timeout != 0 || err != nil || t <= 0 {
					return o, invalid
				}
				o.timeout = t
			}
		case strings.HasPrefix(arg, "-") || o.root != "" || strings.TrimSpace(arg) == "":
			return o, invalid
		default:
			o.root = arg
		}
	}
	if o.root == "" {
		return o, invalid
	}
	if o.timeout == 0 {
		o.timeout = defaultTimeout
	}
	return o, nil
}

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Println(usage)
		return
	}
	o, err := parse(os.Args[1:])
	if err != nil {
		err.Exit()
	}
	reg, err := registry()
	if err != nil {
		err.Exit()
	}
	groups, err := configure(o, reg)
	if err != nil {
		err.Exit()
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	tasks, err := plan(ctx, groups, o)
	if err != nil {
		err.Exit()
	}
	if err := build(ctx, tasks, o.timeout, os.Stdout); err != nil {
		err.Exit()
	}
}
