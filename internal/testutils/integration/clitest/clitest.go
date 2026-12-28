/*
Copyright 2026 The Crossplane Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package clitest runs a command of the crossplane CLI in the test process, through
// kong, and returns what main would do with it: the exit status, and what the command
// wrote. It starts nothing, so a test that needs a cluster or Docker starts that
// itself, and skips when it is not available.
//
// It captures what a command writes through kong (k.Stdout and k.Stderr), and not
// what it prints straight to os.Stdout. It does not model the usage that main prints
// for a command line that is wrong, or the exit on a signal.
package clitest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/internal/config"
	"github.com/crossplane/cli/v2/internal/exitcode"
	"github.com/crossplane/cli/v2/internal/terminal"
)

// A Result is what running a command gave: the exit status that main would exit
// with, and what the command wrote to each stream. Stderr has the error, as main
// prints it, when the command failed.
type Result struct {
	Code   int
	Stdout string
	Stderr string

	// Err is the error of the command, if it failed, as it returned it. It is nil
	// for a command that succeeded, or that exited silently with a status.
	Err error
}

// An Option changes how Run runs a command.
type Option func(*settings)

type settings struct {
	stdin       *string
	kongOptions []kong.Option
	beforeRun   []func()
}

// WithStdin makes standard input the content, for a command that reads it. It
// replaces os.Stdin until the test ends, so such a test does not run in parallel.
func WithStdin(content string) Option {
	return func(c *settings) { c.stdin = &content }
}

// WithBeforeRun calls f after the arguments are parsed, and before the command runs,
// for a test that sets what the command needs on the struct that kong filled, such
// as a client that a flag cannot give. Each call adds a function, which are called
// in order, as the calls of WithKongOptions add options.
func WithBeforeRun(f func()) Option {
	return func(c *settings) { c.beforeRun = append(c.beforeRun, f) }
}

// WithKongOptions adds options to the parser, such as the bindings that a command
// needs.
func WithKongOptions(opts ...kong.Option) Option {
	return func(c *settings) { c.kongOptions = append(c.kongOptions, opts...) }
}

// Run runs the command that argv names, in the tree of commands that cli is, as
// kong parses it, and returns what main would do. cli is a pointer to the struct
// that has the command, with its `cmd:""` tag, as main's does.
//
// The bindings of main that a command can ask for are there: the context, a logger
// that says nothing, a spinner that does not draw, and the config that main has when
// there is no config file. A test can replace any of them with WithKongOptions. A
// command that is not usable fails the test, as does one that kong would exit the
// process for.
func Run(t *testing.T, cli any, argv []string, opts ...Option) Result {
	t.Helper()

	c := &settings{}
	for _, o := range opts {
		o(c)
	}

	if c.stdin != nil {
		replaceStdin(t, *c.stdin)
	}

	// What main binds when there is no config file: the default, and not a config
	// with no version.
	cfg, err := config.Load(afero.NewMemMapFs(), "")
	if err != nil {
		t.Fatalf("cannot get the default config: %v", err)
	}

	var stdout, stderr bytes.Buffer

	parser, err := kong.New(cli, append([]kong.Option{
		kong.Name("crossplane"),
		kong.Writers(&stdout, &stderr),
		kong.Exit(func(int) { t.Fatal("kong tried to exit the test binary") }),
		kong.BindTo(t.Context(), (*context.Context)(nil)),
		kong.BindTo(logging.NewNopLogger(), (*logging.Logger)(nil)),
		kong.BindTo(terminal.NewNopSpinnerPrinter(), (*terminal.SpinnerPrinter)(nil)),
		kong.Bind(cfg),
	}, c.kongOptions...)...)
	if err != nil {
		t.Fatalf("cannot create the kong parser: %v", err)
	}

	kctx, err := parser.Parse(argv)
	if err != nil {
		// A command line that is wrong is an error of kong, which has the status that
		// it exits with: 80, the usage error.
		return finish(parser, err, &stdout, &stderr)
	}

	for _, f := range c.beforeRun {
		f()
	}

	return finish(parser, kctx.Run(), &stdout, &stderr)
}

// finish returns what main does with the error of a command: a silent exit with
// its status, or the error printed, and the status of the error if it has one, or 1.
func finish(parser *kong.Kong, err error, stdout, stderr *bytes.Buffer) Result {
	r := Result{Stdout: stdout.String()}

	if code, silent := exitcode.SilentExit(err); silent {
		r.Code, r.Stderr = code, stderr.String()

		return r
	}

	if err != nil {
		// As main prints it: kong trims the newlines at the end of the message, and
		// indents the lines that follow the first.
		parser.Errorf("%s", err.Error())

		r.Code, r.Err = 1, err

		var coder kong.ExitCoder
		if errors.As(err, &coder) {
			r.Code = coder.ExitCode()
		}
	}

	r.Stderr = stderr.String()

	return r
}

// replaceStdin makes os.Stdin a file that holds content, until the test ends. It is a
// file and not a pipe, so that content larger than the buffer of a pipe does not block
// the test before the command starts.
func replaceStdin(t *testing.T, content string) {
	t.Helper()

	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatalf("cannot create the file of standard input: %v", err)
	}

	if _, err := f.WriteString(content); err != nil {
		t.Fatalf("cannot write standard input: %v", err)
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("cannot rewind standard input: %v", err)
	}

	original := os.Stdin
	os.Stdin = f

	t.Cleanup(func() {
		os.Stdin = original

		_ = f.Close()
	})
}
