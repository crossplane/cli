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

// Package output writes the results of the crossplane test commands in text, JSON
// or YAML. It is separate from the results package, so that the consumers of the
// results do not depend on the encoding.
package output

import (
	"io"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/internal/test/options"
	"github.com/crossplane/cli/v2/internal/test/results"
	validateoutput "github.com/crossplane/cli/v2/pkg/validate/output"
)

// A LintFormatter writes a LintResult to an io.Writer, as the options say.
type LintFormatter interface {
	Format(result *results.LintResult, w io.Writer, opts options.Options) error
}

// LintFormatterFor returns the formatter for the format of the options. The empty
// format is text.
func LintFormatterFor(opts options.Options) (LintFormatter, error) {
	switch opts.Format {
	case validateoutput.FormatText, "":
		return lintTextFormatter{}, nil
	case validateoutput.FormatJSON:
		return lintJSONFormatter{}, nil
	case validateoutput.FormatYAML:
		return lintYAMLFormatter{}, nil
	default:
		return nil, errors.Errorf("unknown output format: %q", opts.Format)
	}
}
