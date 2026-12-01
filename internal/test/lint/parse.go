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
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	serializerjson "k8s.io/apimachinery/pkg/runtime/serializer/json"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	testv1alpha1 "github.com/crossplane/cli/v2/apis/test/v1alpha1"
	"github.com/crossplane/cli/v2/internal/test/testsuite"
)

// parse decodes the content of a testsuite file strictly, with a problem for each
// unknown field. The testsuite is nil when the file cannot be decoded at all.
func parse(path string, data []byte) (*testsuite.TestSuite, []string) {
	scheme := runtime.NewScheme()
	gv := schema.GroupVersion{Group: testv1alpha1.Group, Version: testv1alpha1.Version}
	scheme.AddKnownTypes(gv, &testv1alpha1.CompositionTest{}, &testv1alpha1.OperationTest{})

	decoder := serializerjson.NewSerializerWithOptions(serializerjson.DefaultMetaFactory, scheme, scheme, serializerjson.SerializerOptions{Yaml: true, Strict: true})

	obj, _, err := decoder.Decode(data, nil, nil)
	if err != nil {
		if strict, ok := runtime.AsStrictDecodingError(err); ok {
			problems := make([]string, 0, len(strict.Errors()))
			for _, e := range strict.Errors() {
				// The YAML library puts the line of an error under its own line.
				problems = append(problems, strings.ReplaceAll(e.Error(), "\n  ", " "))
			}

			return testsuite.New(path, obj), problems
		}

		// The errors for a missing or unknown kind quote the whole file.
		if runtime.IsMissingKind(err) || runtime.IsMissingVersion(err) || runtime.IsNotRegisteredError(err) {
			return nil, []string{`the apiVersion and kind must be set to a CompositionTest or an OperationTest, and the names of the fields are case sensitive`}
		}

		return nil, []string{errors.Wrap(err, "cannot parse YAML").Error()}
	}

	return testsuite.New(path, obj), nil
}
