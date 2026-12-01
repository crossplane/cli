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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func selfSignedPEM(t *testing.T) []byte {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-ca"},
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(time.Hour),
		IsCA:         true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// TestLoadCABundle pins the bundle contract: a file with at least one valid
// certificate loads; junk and certificate-free files are rejected with the
// path in the error.
func TestLoadCABundle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	good := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(good, selfSignedPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	junk := filepath.Join(dir, "junk.pem")
	if err := os.WriteFile(junk, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadCABundle(good); err != nil {
		t.Errorf("LoadCABundle(valid) failed: %v", err)
	}
	if _, err := LoadCABundle(junk); err == nil || !strings.Contains(err.Error(), junk) {
		t.Errorf("LoadCABundle(junk) = %v, want an error naming the file", err)
	}
	if _, err := LoadCABundle(filepath.Join(dir, "missing.pem")); err == nil {
		t.Error("LoadCABundle(missing) should fail")
	}
}

// TestMergeCABundles pins the merge contract: bundles concatenate with
// exactly one newline between them, and empty bundles vanish.
func TestMergeCABundles(t *testing.T) {
	t.Parallel()

	got := string(MergeCABundles([]byte("AAA\n\n"), nil, []byte("BBB")))
	if got != "AAA\nBBB\n" {
		t.Errorf("MergeCABundles() = %q, want %q", got, "AAA\nBBB\n")
	}
	if out := MergeCABundles(nil, []byte("")); out != nil {
		t.Errorf("MergeCABundles(empty) = %q, want nil", out)
	}
}
