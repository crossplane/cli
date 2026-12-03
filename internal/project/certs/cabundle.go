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

package certs

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"os"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
)

// LoadCABundle loads a PEM-encoded CA bundle from a file and validates that
// it contains at least one valid certificate.
func LoadCABundle(path string) ([]byte, error) {
	caData, err := os.ReadFile(path) //nolint:gosec // The path is provided by the user.
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read CA bundle file %s", path)
	}
	if err := validateCABundle(caData); err != nil {
		return nil, errors.Wrapf(err, "invalid CA bundle in %s", path)
	}

	return caData, nil
}

// validateCABundle ensures the provided data contains at least one valid
// PEM-encoded certificate.
func validateCABundle(caData []byte) error {
	certificateCount := 0

	for block, rest := pem.Decode(caData); block != nil; block, rest = pem.Decode(rest) {
		if block.Type == "CERTIFICATE" {
			if _, err := x509.ParseCertificate(block.Bytes); err != nil {
				return errors.Wrap(err, "invalid certificate found")
			}
			certificateCount++
		}
	}

	if certificateCount == 0 {
		return errors.New("no valid certificates found in CA bundle")
	}

	return nil
}

// MergeCABundles concatenates PEM bundles, ensuring each bundle ends with a
// newline so certificates don't run together. Empty bundles are skipped.
func MergeCABundles(bundles ...[]byte) []byte {
	var merged []byte
	for _, b := range bundles {
		b = bytes.TrimRight(b, "\n")
		if len(b) == 0 {
			continue
		}
		merged = append(merged, b...)
		merged = append(merged, '\n')
	}

	return merged
}
