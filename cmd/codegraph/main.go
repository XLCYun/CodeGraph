package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/XLCYun/CodeGraph/internal/contract"
)

const usage = "Usage: codegraph build <projectRoot> [--config <file>] [--offline]"

type options struct {
	root, config string
	offline      bool
}

func parse(args []string) (options, *contract.Failure) {
	var o options
	invalid := contract.Fail("invalid_request", usage)
	if len(args) == 0 || args[0] != "build" {
		return o, invalid
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--offline":
			o.offline = true
		case arg == "--config" || strings.HasPrefix(arg, "--config="):
			if o.config != "" {
				return o, invalid
			}
			if arg == "--config" {
				i++
				if i == len(args) || strings.HasPrefix(args[i], "--") {
					return o, invalid
				}
				o.config = args[i]
			} else {
				o.config = strings.TrimPrefix(arg, "--config=")
			}
			if strings.TrimSpace(o.config) == "" {
				return o, invalid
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
	req, err := configure(o)
	if err != nil {
		err.Exit()
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	path, err := analyzer(ctx, req.Project.Language, o.offline)
	if err != nil {
		err.Exit()
	}
	data, err := analyze(ctx, path, req)
	if err != nil {
		err.Exit()
	}
	if _, e := os.Stdout.Write(append(data, '\n')); e != nil {
		os.Exit(1)
	}
}
