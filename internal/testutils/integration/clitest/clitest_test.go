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

package clitest

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/internal/config"
	"github.com/crossplane/cli/v2/internal/exitcode"
)

// The commands that the tests run: one for each thing that a command can do.
type (
	okCmd     struct{}
	silentCmd struct{}
	errorCmd  struct{}
	codedCmd  struct{}
	stdinCmd  struct{}
	argsCmd   struct {
		Names []string `arg:""`
	}
	multilineCmd struct{}
	sizeCmd      struct{}
	configCmd    struct{}
	hookCmd      struct {
		// Value is set by the test, after the arguments are parsed.
		Value string
	}
)

func (okCmd) Run(k *kong.Context) error {
	_, err := fmt.Fprintln(k.Stdout, "hello")

	return err
}

func (silentCmd) Run(k *kong.Context) error {
	_, _ = fmt.Fprintln(k.Stdout, "report")

	return exitcode.ExitError{Code: 3}
}

func (errorCmd) Run() error { return errors.New("it broke") }

func (codedCmd) Run() error {
	return exitcode.ExitError{Err: errors.New("found problems"), Code: 2}
}

func (stdinCmd) Run(k *kong.Context) error {
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(k.Stdout, "%q", b)

	return err
}

func (argsCmd) Run() error { return nil }

// multilineError ends with newlines, as the errors that are joined from several lines do.
const multilineError = "first line\nsecond line\n\n"

func (multilineCmd) Run() error { return errors.New(multilineError) }

func (sizeCmd) Run(k *kong.Context) error {
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(k.Stdout, "%d", len(b))

	return err
}

func (configCmd) Run(k *kong.Context, cfg *config.Config) error {
	_, err := fmt.Fprint(k.Stdout, cfg.Version)

	return err
}

func (c *hookCmd) Run(k *kong.Context) error {
	_, err := fmt.Fprint(k.Stdout, c.Value)

	return err
}

type tree struct {
	OK     okCmd     `cmd:""`
	Silent silentCmd `cmd:""`
	Error  errorCmd  `cmd:""`
	Coded  codedCmd  `cmd:""`
	Stdin  stdinCmd  `cmd:""`
	Args   argsCmd   `cmd:""`
	Hook   hookCmd   `cmd:""`
	Config configCmd `cmd:""`

	Multiline multilineCmd `cmd:""`
	Size      sizeCmd      `cmd:""`
}

func TestRun(t *testing.T) {
	cases := map[string]struct {
		reason string
		argv   []string
		opts   []Option
		want   Result

		// wantErr is whether the result has the error of the command.
		wantErr bool
	}{
		"Success": {
			reason: "A command that succeeds exits 0, and its output is what it wrote.",
			argv:   []string{"ok"},
			want:   Result{Stdout: "hello\n"},
		},
		"SilentExit": {
			reason: "A silent exit is the status of the error, with nothing printed: it is a result, and not an error.",
			argv:   []string{"silent"},
			want:   Result{Code: 3, Stdout: "report\n"},
		},
		"Error": {
			reason:  "An error exits 1, and is printed as main prints it.",
			argv:    []string{"error"},
			want:    Result{Code: 1, Stderr: "crossplane: error: it broke\n"},
			wantErr: true,
		},
		"ErrorWithAStatus": {
			reason:  "An error that has a status exits with it, and is printed.",
			argv:    []string{"coded"},
			want:    Result{Code: 2, Stderr: "crossplane: error: found problems\n"},
			wantErr: true,
		},
		"UsageError": {
			reason:  "A command line that kong cannot parse is the usage error, 80.",
			argv:    []string{"nothing"},
			want:    Result{Code: 80, Stderr: "crossplane: error: unexpected argument nothing\n"},
			wantErr: true,
		},
		"MissingArgument": {
			reason:  "A missing argument is the usage error too.",
			argv:    []string{"args"},
			want:    Result{Code: 80, Stderr: "crossplane: error: expected \"<names> ...\"\n"},
			wantErr: true,
		},
		"MultilineError": {
			reason:  "An error with several lines is printed as kong prints it: the lines after the first are indented, and the newlines at the end are trimmed.",
			argv:    []string{"multiline"},
			want:    Result{Code: 1, Stderr: "crossplane: error: first line\n" + strings.Repeat(" ", len("crossplane: error: ")) + "second line\n"},
			wantErr: true,
		},
		"StandardInput": {
			reason: "The command reads the content that it is given as its standard input.",
			argv:   []string{"stdin"},
			opts:   []Option{WithStdin("from the test\n")},
			want:   Result{Stdout: `"from the test\n"`},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := Run(t, &tree{}, tc.argv, tc.opts...)

			if diff := cmp.Diff(tc.want, got, cmpopts.IgnoreFields(Result{}, "Err")); diff != "" {
				t.Errorf("%s\nRun(...): -want, +got:\n%s", tc.reason, diff)
			}

			if (got.Err != nil) != tc.wantErr {
				t.Errorf("%s\nRun(...): the error is %v, and it should be set: %t", tc.reason, got.Err, tc.wantErr)
			}
		})
	}
}

func TestWithBeforeRunTwice(t *testing.T) {
	cli := &tree{}

	got := Run(t, cli, []string{"hook"},
		WithBeforeRun(func() { cli.Hook.Value = "first" }),
		WithBeforeRun(func() { cli.Hook.Value += " second" }),
	)

	if got.Code != 0 || got.Stdout != "first second" {
		t.Errorf("Run(...): want both hooks called, in order, got %+v", got)
	}
}

// A command that asks for the config, as many do, gets the default one, and a test
// can replace it.
func TestConfigBinding(t *testing.T) {
	if got := Run(t, &tree{}, []string{"config"}); got.Code != 0 || got.Stdout != "1" {
		t.Errorf("Run(...): want the default config, which has the version 1, got %+v", got)
	}

	got := Run(t, &tree{}, []string{"config"}, WithKongOptions(kong.Bind(&config.Config{Version: 7})))
	if got.Code != 0 || got.Stdout != "7" {
		t.Errorf("Run(...): want the config of the test, got %+v", got)
	}
}

func TestWithBeforeRun(t *testing.T) {
	cli := &tree{}

	got := Run(t, cli, []string{"hook"}, WithBeforeRun(func() { cli.Hook.Value = "set before the run" }))

	if got.Code != 0 || got.Stdout != "set before the run" {
		t.Errorf("Run(...): the command did not run with what the hook set: %+v", got)
	}
}

func TestStandardInputIsRestored(t *testing.T) {
	original := os.Stdin

	t.Run("replaced", func(t *testing.T) {
		Run(t, &tree{}, []string{"stdin"}, WithStdin("x"))
	})

	if os.Stdin != original {
		t.Errorf("os.Stdin is not restored when the test ends")
	}
}

type logCmd struct{}

func (logCmd) Run(l logging.Logger) error {
	l.Info("from the command")

	return nil
}

type logTree struct {
	Log logCmd `cmd:""`
}

// spyLogger remembers that it was used.
type spyLogger struct{ used *bool }

func (s spyLogger) Info(string, ...any)              { *s.used = true }
func (s spyLogger) Debug(string, ...any)             {}
func (s spyLogger) WithValues(...any) logging.Logger { return s }

// A test that gives its own binding, such as a logger that writes to the test, has it
// used in place of the one that does not say anything.
func TestWithKongOptionsReplacesABinding(t *testing.T) {
	used := false

	Run(t, &logTree{}, []string{"log"}, WithKongOptions(kong.BindTo(spyLogger{&used}, (*logging.Logger)(nil))))

	if !used {
		t.Errorf("Run(...): the logger of the test was not the one that the command got")
	}
}

// The content of standard input can be larger than the buffer of a pipe, which
// would block the test before the command starts.
func TestLargeStandardInput(t *testing.T) {
	const size = 4 << 20

	got := Run(t, &tree{}, []string{"size"}, WithStdin(strings.Repeat("x", size)))

	if got.Code != 0 || got.Stdout != strconv.Itoa(size) {
		t.Errorf("Run(...): the command did not read all of standard input: %+v", got)
	}
}
