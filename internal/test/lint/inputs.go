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

package lint

import (
	"fmt"
	"reflect"
	"strings"

	testv1alpha1 "github.com/crossplane/cli/v2/apis/test/v1alpha1"
)

// checkInputs returns the errors of the inputs of a test case that are resources:
// a required one is not set, or both .raw and .path are. prefix is the path of
// the inputs in the file.
func checkInputs(prefix string, inputs any) []string {
	var errs []string

	v := reflect.ValueOf(inputs)

	for i := range v.NumField() {
		var (
			hasRaw bool
			path   string
		)

		switch in := v.Field(i).Interface().(type) {
		case testv1alpha1.Resource:
			hasRaw, path = len(in.Raw.Raw) > 0, in.Path
		case testv1alpha1.Resources:
			hasRaw, path = len(in.Raw) > 0, in.Path
		default:
			continue
		}

		name, options, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		field := prefix + "." + name

		switch {
		case !hasRaw && path == "" && !strings.Contains(options, "omitempty"):
			errs = append(errs, fmt.Sprintf("%s is required: set one of .raw or .path", field))
		case hasRaw && path != "":
			errs = append(errs, fmt.Sprintf("%s: .raw and .path are mutually exclusive", field))
		}
	}

	return errs
}
