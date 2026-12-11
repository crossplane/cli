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

// Package config implements loading the crossplane CLI config file.
package config

import (
	iofs "io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/afero"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
)

const version1 = 1

// Config is the on-disk configuration for the crossplane CLI.
type Config struct {
	// Version is the version of the config file.
	Version int `json:"version"`

	Features Features `json:"features,omitzero"`

	Trace Trace `json:"trace,omitzero"`
}

// Trace configures defaults for the trace command.
type Trace struct {
	// Output is the output format trace uses when the --output flag is not
	// set. Accepts the same values as the flag, for example "wide" or
	// "custom-columns=HEADER:JSONPATH[,HEADER:JSONPATH...]".
	Output string `json:"output,omitempty"`
}

// Features configures feature visibility.
type Features struct {
	EnableAlpha bool `json:"enableAlpha,omitempty"`
	DisableBeta bool `json:"disableBeta,omitempty"`

	// GenerateGoModelAccessors enables generation of GetX/SetX accessor methods
	// on generated Go models. Disabled by default; opt in to use generics and
	// interfaces over generated resources.
	GenerateGoModelAccessors bool `json:"generateGoModelAccessors,omitempty"`

	// GenerateGoRuntimeObjects enables generation of runtime.Object,
	// metav1.Object, and metav1.ListInterface methods, plus per-package
	// AddToScheme helpers, on generated Go models. Disabled by default; opt
	// in to register generated types with a runtime.Scheme and use them as
	// sigs.k8s.io/controller-runtime client.Object/client.ObjectList values.
	GenerateGoRuntimeObjects bool `json:"generateGoRuntimeObjects,omitempty"`

	// GenerateGoRequiredObjectFields enables generating a required
	// object-typed property (e.g. a managed resource's spec.forProvider) as a
	// non-pointer value instead of the all-pointer/all-optional default.
	// Disabled by default; it's a breaking change for any consumer that
	// constructs such a field as a pointer or nil-checks it.
	GenerateGoRequiredObjectFields bool `json:"generateGoRequiredObjectFields,omitempty"`

	// EnablePipelineOCIReferences is an alpha feature that makes project
	// builds reference embedded functions by OCI reference in Composition and
	// Operation pipelines, using the pipeline step's function field. Pipeline
	// steps reference an embedded function by its path in the project, for
	// example "function: ./functions/my-function". Embedded functions are no
	// longer dependencies of the built Configuration, and local dev control
	// planes run Crossplane with --enable-pipeline-oci-references. Requires
	// Crossplane v2.5 or later.
	EnablePipelineOCIReferences bool `json:"enablePipelineOCIReferences,omitempty"`
}

// Load reads a Config from path. A missing file is not an error; the zero
// Config is returned. Unknown fields in the file are an error so typos in
// flag names surface immediately.
func Load(fs afero.Fs, path string) (*Config, error) {
	if path == "" {
		return &Config{Version: version1}, nil
	}
	data, err := afero.ReadFile(fs, path)
	if err != nil {
		if errors.Is(err, iofs.ErrNotExist) {
			return &Config{Version: version1}, nil
		}
		return nil, errors.Wrapf(err, "cannot read config file %s", path)
	}

	cfg := &Config{}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, errors.Wrapf(err, "cannot parse config file %s", path)
	}

	if cfg.Version != version1 {
		return nil, errors.Errorf("unsupported config version %d", cfg.Version)
	}

	return cfg, nil
}

// ResolvePath returns the path to the config file, in priority order:
//  1. flag - the value of the --config flag, if any.
//  2. The CROSSPLANE_CONFIG environment variable.
//  3. DefaultPath() (XDG/HOME-derived).
//
// An empty string is returned only if no source produces one.
func ResolvePath(flag string) string {
	if flag != "" {
		return flag
	}
	if v := os.Getenv("CROSSPLANE_CONFIG"); v != "" {
		return v
	}
	return defaultPath()
}

// defaultPath returns the default location of the config file:
// $XDG_CONFIG_HOME/crossplane/config.yaml, falling back to
// ~/.config/crossplane/config.yaml when XDG_CONFIG_HOME is unset.
// Returns "" if a home directory cannot be determined.
func defaultPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "crossplane", "config.yaml")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "crossplane", "config.yaml")
}

// Save writes cfg as YAML to path. It creates parent directories with mode
// 0o755 and writes the file with mode 0o600. An empty path is an error.
func Save(fs afero.Fs, path string, cfg *Config) error {
	if path == "" {
		return errors.New("cannot save config: empty path")
	}
	if cfg.Version == 0 {
		cfg.Version = version1
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return errors.Wrap(err, "cannot marshal config")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := fs.MkdirAll(dir, 0o755); err != nil {
			return errors.Wrapf(err, "cannot create config directory %s", dir)
		}
	}
	if err := afero.WriteFile(fs, path, data, 0o600); err != nil {
		return errors.Wrapf(err, "cannot write config file %s", path)
	}
	return nil
}
