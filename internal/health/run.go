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

package health

import (
	"strconv"
	"strings"
)

// Composite is one composite of a run as the engine observed it.
type Composite struct {
	// Key is the composite's Key: the input's identity, a claim or an XR.
	Key string
	// Health is the composite's own live health, or nil when it has none: it
	// is not in the cluster, it errored, or it was filtered out.
	Health *Health
	// Composed is every composed resource the engine observed, nested ones
	// included with Via set, in the engine's order. Each ID is its Key.
	Composed []Item
}

// Run is a run's health, summarized once by Build.
type Run struct {
	// Owned holds, for each composite, the indexes into its Composed of the
	// unhealthy resources it lists, ownership resolved by OwnedElsewhere, and
	// before any renderer filters out the resources it shows elsewhere.
	Owned [][]int
	// Counts are the run's health counts, for its summary line.
	Counts Counts
	// Failing reports whether anything in the run is failing, which sets exit
	// bit 4.
	Failing bool
}

// Build summarizes the health of a run of composites, which shows the shown
// resources (its plans) itself. It tallies, in order, the composites with
// health of their own, the shown resources, and each owned resource that is
// not shown. Failing is set when anything tallied is failing, before the
// tally drops repeats, so it can be set by a resource that counts under an
// earlier health.
//
// A shown resource whose ID has no kind and no name, as a plan's can, is
// never taken for another, so each counts.
func Build(composites []Composite, shown []Item) Run {
	entries := make([]Entry, len(composites))
	for i, c := range composites {
		entries[i] = Entry{Key: c.Key, HasHealth: c.Health != nil}
		for _, it := range c.Composed {
			entries[i].Composes = append(entries[i].Composes, it.ID)
		}
	}
	ownedElsewhere := OwnedElsewhere(entries)

	r := Run{Owned: make([][]int, len(composites))}
	for i, c := range composites {
		for j, it := range c.Composed {
			if it.Health.Unhealthy() && !ownedElsewhere[i][it.ID] {
				r.Owned[i] = append(r.Owned[i], j)
			}
		}
	}

	t := &Tally{}
	for _, c := range composites {
		if c.Health != nil {
			t.Composite(c.Key, c.Health)
		}
	}

	isShown := map[string]bool{}
	for i, it := range shown {
		key := it.ID
		if unnamed(key) {
			// A Key starts with a kind or "/", so this one can match no other.
			key = "#" + strconv.Itoa(i)
		}
		isShown[key] = true
		t.Resource(key, it.Health)
	}

	for i, owned := range r.Owned {
		for _, j := range owned {
			it := composites[i].Composed[j]
			if !isShown[it.ID] {
				t.Resource(it.ID, it.Health)
			}
		}
	}

	r.Counts = t.Counts()
	r.Failing = t.failing

	return r
}

// unnamed reports whether id is the Key of a resource with no kind and no
// name, such as Key("", "", ns, ""), or empty.
func unnamed(id string) bool {
	return id == "" || (strings.HasPrefix(id, "/") && strings.HasSuffix(id, "/") && strings.Count(id, "/") == 2)
}
