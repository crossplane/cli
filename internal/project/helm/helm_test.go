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

import "testing"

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
