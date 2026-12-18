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

// Package helm implements a helm chart installer.
package helm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/spf13/afero"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/registry"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/client-go/rest"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
)

const (
	helmDriverSecret = "secret"
	defaultCacheDir  = ".cache/crossplane/charts"
	allVersions      = ">0.0.0-0"
	waitTimeout      = 10 * time.Minute
)

// Manager installs and manages Helm charts in a Kubernetes cluster.
type Manager struct {
	repoURL       string
	chartRef      string
	chartName     string
	releaseName   string
	namespace     string
	cacheDir      string
	wait          bool
	versionFilter func(version string) bool
	// listVersions lists the chart's available versions; tests inject a
	// fake, the default reads OCI registry tags.
	listVersions func(chartRef string) ([]string, error)
	log          logging.Logger
	fs           afero.Fs

	pullClient    *puller
	getClient     helmGetter
	installClient helmInstaller
}

type helmGetter interface {
	Run(ref string) (*release.Release, error)
}

type helmInstaller interface {
	Run(ch *chart.Chart, values map[string]any) (*release.Release, error)
}

// ManagerOption configures a Manager.
type ManagerOption func(*Manager)

// WithVersionFilter limits which chart versions may be installed when no
// explicit version is given: the latest version passing the filter is
// installed instead of the repository's latest. Useful for distributions
// whose repositories also carry pre-release builds. Only supported for OCI
// repositories.
func WithVersionFilter(f func(version string) bool) ManagerOption {
	return func(m *Manager) {
		m.versionFilter = f
	}
}

// Wait configures the manager to wait for operations to complete.
func Wait() ManagerOption {
	return func(m *Manager) {
		m.wait = true
	}
}

// WithLogger sets the logger for the manager.
func WithLogger(l logging.Logger) ManagerOption {
	return func(m *Manager) {
		m.log = l
	}
}

type puller struct {
	*action.Pull

	regClient *registry.Client
}

// listVersions returns the versions available for the chart. Only OCI
// repositories are supported; a classic repository returns an error.
func (p *puller) listVersions(chartRef string) ([]string, error) {
	if !registry.IsOCI(chartRef) {
		return nil, errors.New("listing chart versions is only supported for OCI repositories")
	}

	tags, err := p.regClient.Tags(strings.TrimPrefix(chartRef, "oci://"))
	if err != nil {
		return nil, errors.Wrap(err, "failed to list tags from OCI registry")
	}
	return tags, nil
}

// NewManager builds a helm install manager.
func NewManager(config *rest.Config, chartName, repoURL, namespace string, opts ...ManagerOption) (*Manager, error) {
	m := &Manager{
		repoURL:     repoURL,
		chartRef:    chartName,
		chartName:   chartName,
		releaseName: chartName,
		namespace:   namespace,
		log:         logging.NewNopLogger(),
		fs:          afero.NewOsFs(),
	}
	for _, o := range opts {
		o(m)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	m.cacheDir = filepath.Join(home, defaultCacheDir)

	actionConfig := new(action.Configuration)
	if err := actionConfig.Init(newRESTClientGetter(config, namespace), namespace, helmDriverSecret, func(format string, v ...any) {
		m.log.Debug(fmt.Sprintf(format, v...))
	}); err != nil {
		return nil, err
	}

	if _, err := m.fs.Stat(m.cacheDir); err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		if err := m.fs.MkdirAll(m.cacheDir, 0o755); err != nil {
			return nil, err
		}
	}

	// Pull Client. For a classic chart repository the chart is located by
	// repository URL and chart name; for an OCI repository (oci://) the
	// chart ref is the full OCI reference and a registry client resolves
	// it, with helm's usual credential resolution.
	rc, err := registry.NewClient()
	if err != nil {
		return nil, errors.Wrap(err, "failed to build helm registry client")
	}
	p := action.NewPullWithOpts(action.WithConfig(&action.Configuration{
		RegistryClient: rc,
	}))
	p.DestDir = m.cacheDir
	p.Devel = true
	p.Settings = &cli.EnvSettings{}
	p.RepoURL, m.chartRef = chartLocation(chartName, repoURL)
	m.pullClient = &puller{Pull: p, regClient: rc}
	m.listVersions = m.pullClient.listVersions

	// Get Client
	m.getClient = action.NewGet(actionConfig)

	// Install Client
	ic := action.NewInstall(actionConfig)
	ic.Namespace = namespace
	ic.CreateNamespace = false
	ic.ReleaseName = chartName
	ic.Wait = m.wait
	ic.Timeout = waitTimeout
	m.installClient = ic

	return m, nil
}

// chartLocation returns the pull client's repository URL and the chart ref
// for a chart in the given repository. A classic repository locates charts
// by repository URL and chart name; an OCI repository (oci://) wants no
// repository URL and a chart ref that is the chart's full OCI reference.
func chartLocation(chartName, repoURL string) (pullRepoURL, chartRef string) {
	if registry.IsOCI(repoURL) {
		return "", strings.TrimSuffix(repoURL, "/") + "/" + chartName
	}
	return repoURL, chartName
}

// GetCurrentVersion gets the current version of the chart in the cluster.
func (m *Manager) GetCurrentVersion() (string, error) {
	r, err := m.getClient.Run(m.chartName)
	if err != nil {
		return "", errors.Wrapf(err, "could not identify installed release for %s in namespace %s", m.chartName, m.namespace)
	}
	if r == nil || r.Chart == nil || r.Chart.Metadata == nil {
		return "", errors.New("could not identify current version")
	}
	return r.Chart.Metadata.Version, nil
}

// GetCurrentValues gets the values the chart's current release in the cluster
// was installed with. It returns only the values supplied at install time, not
// the chart's defaults.
func (m *Manager) GetCurrentValues() (map[string]any, error) {
	r, err := m.getClient.Run(m.chartName)
	if err != nil {
		return nil, errors.Wrapf(err, "could not identify installed release for %s in namespace %s", m.chartName, m.namespace)
	}
	if r == nil {
		return nil, errors.New("could not identify current release")
	}
	return r.Config, nil
}

// Install installs the chart in the cluster.
func (m *Manager) Install(version string, parameters map[string]any) error {
	// Make sure no version is already installed.
	current, err := m.GetCurrentVersion()
	if err == nil {
		return errors.Errorf("chart already installed with version %s", current)
	}
	if !errors.Is(err, driver.ErrReleaseNotFound) {
		// Some other error getting the current version - check if it's because
		// the release wasn't found.
		if !strings.Contains(err.Error(), "not found") {
			return errors.Wrap(err, "could not verify that chart is not already installed")
		}
	}

	if version == "" && m.versionFilter != nil {
		version, err = m.latestFilteredVersion()
		if err != nil {
			return err
		}
	}

	helmChart, err := m.pullAndLoad(version)
	if err != nil {
		return err
	}

	_, err = m.installClient.Run(helmChart, parameters)
	return err
}

func (m *Manager) pullAndLoad(version string) (*chart.Chart, error) {
	if version != "" {
		fileName := filepath.Join(m.cacheDir, fmt.Sprintf("%s-%s.tgz", m.chartName, version))
		if _, err := m.fs.Stat(fileName); err != nil {
			m.pullClient.DestDir = m.cacheDir
			m.pullClient.Version = version
			if _, err := m.pullClient.Run(m.chartRef); err != nil {
				return nil, errors.Wrap(err, "could not pull chart")
			}
		}
		return loader.Load(fileName)
	}

	tmp, err := afero.TempDir(m.fs, m.cacheDir, "")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := m.fs.RemoveAll(tmp); err != nil {
			m.log.Debug("failed to clean up temporary directory", "error", err)
		}
	}()
	m.pullClient.DestDir = tmp
	m.pullClient.Version = allVersions
	if _, err := m.pullClient.Run(m.chartRef); err != nil {
		return nil, errors.Wrap(err, "could not pull chart")
	}
	files, err := afero.ReadDir(m.fs, tmp)
	if err != nil {
		return nil, errors.Wrap(err, "could not identify chart pulled as latest")
	}
	if len(files) != 1 {
		return nil, errors.Errorf("corrupt chart tmp directory, consider removing cache (%s)", m.cacheDir)
	}
	tmpFileName := filepath.Join(tmp, files[0].Name())
	c, err := loader.Load(tmpFileName)
	if err != nil {
		return nil, err
	}
	fileName := filepath.Join(m.cacheDir, fmt.Sprintf("%s-%s.tgz", m.chartName, c.Metadata.Version))
	if err := m.fs.Rename(tmpFileName, fileName); err != nil {
		return nil, errors.Wrap(err, "could not move latest pulled chart to cache")
	}
	return c, nil
}

// latestFilteredVersion returns the highest semver version of the chart
// that passes the manager's version filter.
func (m *Manager) latestFilteredVersion() (string, error) {
	versions, err := m.listVersions(m.chartRef)
	if err != nil {
		return "", errors.Wrap(err, "failed to list chart versions")
	}

	var latest *semver.Version
	for _, v := range versions {
		if !m.versionFilter(v) {
			continue
		}
		sv, err := semver.NewVersion(v)
		if err != nil {
			// Ignore non-semver tags.
			continue
		}
		if latest == nil || sv.GreaterThan(latest) {
			latest = sv
		}
	}
	if latest == nil {
		return "", errors.Errorf("no version of chart %s passes the version filter", m.chartName)
	}

	return latest.Original(), nil
}
