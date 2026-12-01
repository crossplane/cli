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

package helm

import (
	"strings"
	"testing"
)

// TestChartLocation pins how charts are located per repository flavor: a
// classic repository by URL plus chart name, an OCI repository by the
// chart's full OCI reference with no repository URL.
func TestChartLocation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		chartName   string
		repoURL     string
		wantRepoURL string
		wantRef     string
	}{
		"ClassicRepository": {
			chartName:   "crossplane",
			repoURL:     "https://charts.crossplane.io/stable",
			wantRepoURL: "https://charts.crossplane.io/stable",
			wantRef:     "crossplane",
		},
		"OCIRepository": {
			chartName:   "crossplane",
			repoURL:     "oci://xpkg.example.org/charts",
			wantRepoURL: "",
			wantRef:     "oci://xpkg.example.org/charts/crossplane",
		},
		"OCIRepositoryTrailingSlash": {
			chartName:   "crossplane",
			repoURL:     "oci://xpkg.example.org/charts/",
			wantRepoURL: "",
			wantRef:     "oci://xpkg.example.org/charts/crossplane",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gotRepoURL, gotRef := chartLocation(tc.chartName, tc.repoURL)
			if gotRepoURL != tc.wantRepoURL {
				t.Errorf("chartLocation() repoURL = %q, want %q", gotRepoURL, tc.wantRepoURL)
			}
			if gotRef != tc.wantRef {
				t.Errorf("chartLocation() chartRef = %q, want %q", gotRef, tc.wantRef)
			}
		})
	}
}

// TestLatestFilteredVersion pins how a version filter selects the installed
// version when none is given: the highest semver version passing the
// filter, ignoring non-semver tags, and an error when nothing passes.
func TestLatestFilteredVersion(t *testing.T) {
	t.Parallel()

	stable := func(v string) bool {
		return !strings.Contains(v, "rc")
	}

	cases := map[string]struct {
		versions []string
		filter   func(string) bool
		want     string
		wantErr  bool
	}{
		"PicksHighestPassing": {
			versions: []string{"2.0.0-up.1", "2.1.0-up.3", "2.1.0-up.2", "2.2.0-rc.0.up.1"},
			filter:   stable,
			want:     "2.1.0-up.3",
		},
		"IgnoresNonSemverTags": {
			versions: []string{"latest", "2.1.0-up.1"},
			filter:   stable,
			want:     "2.1.0-up.1",
		},
		"NothingPasses": {
			versions: []string{"2.2.0-rc.0.up.1"},
			filter:   stable,
			wantErr:  true,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := &Manager{
				chartName:     "crossplane",
				chartRef:      "oci://xpkg.example.org/charts/crossplane",
				versionFilter: tc.filter,
				listVersions:  func(string) ([]string, error) { return tc.versions, nil },
			}

			got, err := m.latestFilteredVersion()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("latestFilteredVersion() = %q, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("latestFilteredVersion() failed: %v", err)
			}
			if got != tc.want {
				t.Errorf("latestFilteredVersion() = %q, want %q", got, tc.want)
			}
		})
	}
}
