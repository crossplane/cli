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

package project

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/spf13/afero"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	"github.com/crossplane/cli/v2/apis/dev/v1alpha1"
	"github.com/crossplane/cli/v2/internal/project/controlplane"
	"github.com/crossplane/cli/v2/internal/project/projectfile"
	"github.com/crossplane/cli/v2/internal/terminal"

	_ "embed"
)

//go:embed help/stop.md
var stopHelp string

// StopCmd tears down a local dev control plane.
type StopCmd struct {
	ProjectFile      string `default:"${project_file}"                                                                                                                              help:"Path to project definition." short:"f"`
	ControlPlaneName string `help:"Name of the dev control plane. Defaults to project name."`
	Provider         string `help:"Dev control plane provider the project runs on. Defaults to the provider in the project's runtime configuration, or the built-in kind provider."`
	RegistryDir      string `help:"Directory for local registry images."`
}

// Help returns help for the stop command.
func (c *StopCmd) Help() string {
	return stopHelp
}

// Run executes the stop command.
func (c *StopCmd) Run(logger logging.Logger, sp terminal.SpinnerPrinter) error {
	ctx := context.Background()

	var proj *v1alpha1.Project
	name := c.ControlPlaneName
	providerName := c.Provider
	if name == "" || providerName == "" {
		projFilePath, err := filepath.Abs(c.ProjectFile)
		if err != nil {
			return err
		}
		projDirPath := filepath.Dir(projFilePath)
		projFS := afero.NewBasePathFs(afero.NewOsFs(), projDirPath)

		projFileName := filepath.Base(c.ProjectFile)
		prj, err := projectfile.Parse(projFS, projFileName)
		switch {
		case err == nil:
			proj = prj
			if name == "" {
				name = "crossplane-" + prj.Name
			}
			if providerName == "" && prj.Spec.Runtime != nil {
				providerName = prj.Spec.Runtime.Provider
			}
		case name == "":
			return errors.New("this is not a project directory; use --control-plane-name to specify the control plane name")
		}
	}

	provider, err := controlplane.LookupProvider(providerName)
	if err != nil {
		return err
	}

	// Only the built-in kind provider understands kind options.
	var po any
	if _, ok := provider.(*controlplane.KindProvider); ok {
		po = controlplane.KindOptions{RegistryDir: c.RegistryDir}
	}

	logger.Debug("Tearing down dev control plane", "name", name)
	if err := sp.WrapWithSuccessSpinner("Tearing down control plane", func() error {
		return provider.Teardown(ctx, controlplane.EnsureOptions{Name: name, Logger: logger, Project: proj}, po)
	}); err != nil {
		return err
	}

	fmt.Printf("Dev control plane %q has been torn down.\n", name) //nolint:forbidigo // CLI output.
	return nil
}
