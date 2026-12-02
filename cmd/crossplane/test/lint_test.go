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

package test

import (
	"bytes"
	"io"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/spf13/afero"

	"github.com/crossplane/cli/v2/internal/test/options"
	"github.com/crossplane/cli/v2/internal/testutils/golden"
)

func TestLintRun(t *testing.T) {
	targets := []string{"testdata/testsuites/compositiontest", "testdata/testsuites/operationtest"}

	cases := map[string]struct {
		reason string
		output options.Format
		golden string
	}{
		"Text": {
			reason: "The valid testsuites should pass, and be printed as text.",
			output: options.FormatText,
			golden: "testdata/expected/lint/text.output",
		},
		"JSON": {
			reason: "The valid testsuites should pass, and be printed as JSON.",
			output: options.FormatJSON,
			golden: "testdata/expected/lint/json.output",
		},
		"YAML": {
			reason: "The valid testsuites should pass, and be printed as YAML.",
			output: options.FormatYAML,
			golden: "testdata/expected/lint/yaml.output",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			kctx := &kong.Context{Kong: &kong.Kong{Stdout: buf, Stderr: io.Discard}}
			cmd := &LintCmd{Targets: targets, Output: tc.output, fs: afero.NewOsFs()}

			if err := cmd.Run(kctx); err != nil {
				t.Errorf("\n%s\nRun(...): unexpected error: %v", tc.reason, err)
			}

			golden.Assert(t, tc.golden, buf.String())
		})
	}
}
