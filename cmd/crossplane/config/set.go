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

package config

import (
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/internal/config"
)

type setCmd struct {
	Key   string `arg:"" help:"Key to set (for example, features.enableAlpha)."`
	Value string `arg:"" help:"Value to assign."`

	fs afero.Fs
}

type boolSetter func(c *config.Config, v bool)

// boolKeys maps supported dotted config keys to setter functions. Adding a new
// boolean key is a single entry here.
//
//nolint:gochecknoglobals // This is a constant.
var boolKeys = map[string]boolSetter{
	"features.enableAlpha":                    func(c *config.Config, v bool) { c.Features.EnableAlpha = v },
	"features.disableBeta":                    func(c *config.Config, v bool) { c.Features.DisableBeta = v },
	"features.generateGoModelAccessors":       func(c *config.Config, v bool) { c.Features.GenerateGoModelAccessors = v },
	"features.generateGoRuntimeObjects":       func(c *config.Config, v bool) { c.Features.GenerateGoRuntimeObjects = v },
	"features.generateGoRequiredObjectFields": func(c *config.Config, v bool) { c.Features.GenerateGoRequiredObjectFields = v },
	"features.enablePipelineOCIReferences": func(c *config.Config, v bool) {
		c.Features.EnablePipelineOCIReferences = v
	},
}

type stringSetter func(c *config.Config, v string)

// stringKeys maps supported dotted config keys to setter functions for keys
// holding free-form string values. Adding a new string key is a single entry
// here.
//
//nolint:gochecknoglobals // This is a constant.
var stringKeys = map[string]stringSetter{
	"trace.output": func(c *config.Config, v string) { c.Trace.Output = v },
}

func (c *setCmd) AfterApply() error {
	c.fs = afero.NewOsFs()
	return nil
}

// Run sets a config value and writes the file.
func (c *setCmd) Run(path ConfigPath) error {
	p := string(path)
	if p == "" {
		return errors.New("cannot determine config file path; pass --config or set CROSSPLANE_CONFIG")
	}

	var apply func(cfg *config.Config)

	switch {
	case boolKeys[c.Key] != nil:
		setter := boolKeys[c.Key]
		v, err := strconv.ParseBool(c.Value)
		if err != nil {
			return errors.Wrapf(err, "invalid bool value %q for key %s", c.Value, c.Key)
		}
		apply = func(cfg *config.Config) { setter(cfg, v) }
	case stringKeys[c.Key] != nil:
		setter := stringKeys[c.Key]
		apply = func(cfg *config.Config) { setter(cfg, c.Value) }
	default:
		return errors.Errorf("unknown config key %q (supported: %s)", c.Key, knownKeysList())
	}

	cfg, err := config.Load(c.fs, p)
	if err != nil {
		return errors.Wrap(err, "cannot load config")
	}

	apply(cfg)

	return config.Save(c.fs, p, cfg)
}

func knownKeysList() string {
	keys := make([]string, 0, len(boolKeys)+len(stringKeys))
	for k := range boolKeys {
		keys = append(keys, k)
	}
	for k := range stringKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
