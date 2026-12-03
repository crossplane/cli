package renderer

import (
	"fmt"
	"io"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	dt "github.com/crossplane/cli/v2/internal/diff/result"
	"github.com/crossplane/cli/v2/internal/health"
)

// refKey identifies ref across API versions, as health.Key does.
func refKey(ref corev1.ObjectReference) string {
	return health.Key(ref.APIVersion, ref.Kind, ref.Namespace, ref.Name)
}

// diffKey identifies d's resource across API versions, as health.Key does.
func diffKey(d *dt.ResourceDiff) string {
	return health.Key(d.Gvk.GroupVersion().String(), d.Gvk.Kind, d.Namespace, d.ResourceName)
}

// refName returns how the diff list names ref, e.g. "Bucket/my-bucket".
func refName(ref corev1.ObjectReference) string {
	return ref.Kind + "/" + ref.Name
}

// unhealthyBlock returns the lines listing what a composite composes that is
// not healthy and has no changes in diffs, or nil when there is nothing. A
// resource a nested composite composes is nested under that composite, as in
// plan output. It skips the keys in skip, which another entry lists.
func unhealthyBlock(h dt.CompositeHealth, diffs map[string]*dt.ResourceDiff, skip map[string]bool, full bool) []string {
	listed := listedDiffs(diffs)

	var items []health.Item

	for _, r := range h.Composed {
		id := refKey(r.ObjectReference)
		if !r.Health.Unhealthy() || listed[id] != "" || skip[id] {
			continue
		}

		items = append(items, blockItem(r))
	}

	return health.Block(items, listed, full)
}

// ownedBlock returns the lines listing the resources of h.Composed at the
// indexes in owned, the unhealthy ones its entry lists in the run's health,
// that have no changes in diffs, or nil when there is nothing. A resource a
// nested composite composes is nested under that composite, as in plan
// output.
func ownedBlock(h dt.CompositeHealth, owned []int, diffs map[string]*dt.ResourceDiff, full bool) []string {
	listed := listedDiffs(diffs)

	var items []health.Item

	for _, j := range owned {
		r := h.Composed[j]
		if listed[refKey(r.ObjectReference)] != "" {
			continue
		}

		items = append(items, blockItem(r))
	}

	return health.Block(items, listed, full)
}

// listedDiffs returns, by key, how the diff list names each resource in diffs
// with changes.
func listedDiffs(diffs map[string]*dt.ResourceDiff) map[string]string {
	listed := map[string]string{}

	for _, d := range diffs {
		if d.DiffType != dt.DiffTypeEqual {
			listed[diffKey(d)] = getKindName(d)
		}
	}

	return listed
}

// blockItem returns r as an item of an unhealthy block.
func blockItem(r dt.ResourceHealth) health.Item {
	it := health.Item{ID: refKey(r.ObjectReference), Name: refName(r.ObjectReference), Health: r.Health}
	if r.Via != nil {
		it.Via, it.ViaName = refKey(*r.Via), refName(*r.Via)
	}

	return it
}

// groupsRun returns the run's health for groups: opts' when set, else one
// built from groups, each a composite, which show their diffs themselves. An
// identity-less group is an empty composite, so it counts nothing.
func groupsRun(opts DiffOptions, groups []dt.XRDiffGroup) health.Run {
	if opts.Health != nil {
		return *opts.Health
	}

	composites := make([]health.Composite, len(groups))

	var shown []health.Item

	for i, g := range groups {
		if !hasIdentity(g) {
			continue
		}

		composites[i] = health.Composite{Key: refKey(g.XR), Health: g.Health.XR}
		for _, r := range g.Health.Composed {
			composites[i].Composed = append(composites[i].Composed, health.Item{ID: refKey(r.ObjectReference), Health: r.Health})
		}

		for _, d := range g.Diffs {
			shown = append(shown, health.Item{ID: diffKey(d), Health: health.Of(d.Current.Raw)})
		}
	}

	return health.Build(composites, shown)
}

// joinLines returns lines, each ended by a newline, or "" when there are
// none.
func joinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}

	return strings.Join(lines, "\n") + "\n"
}

// write writes s to w, or nothing when s is empty.
func write(w io.Writer, s string) error {
	if s == "" {
		return nil
	}

	_, err := fmt.Fprint(w, s)

	return errors.Wrap(err, "cannot write health")
}

// healthDescription returns h's description for a line of its own: the first
// line of health.Lines, with any wrapped message indented beneath it.
func healthDescription(h *health.Health, full bool) []string {
	lines := health.Lines(h, full)
	for i := 1; i < len(lines); i++ {
		lines[i] = "    " + lines[i]
	}

	return lines
}

// tallyComposite adds a top-level composite with ref and health h, and what
// it composes, to t. A composite without health, as one not yet in the
// cluster or whose processing errored, is not counted as a composite, as in
// plan output; where its parent composes it, it counts as a resource.
func tallyComposite(t *health.Tally, ref corev1.ObjectReference, h dt.CompositeHealth, diffs map[string]*dt.ResourceDiff) {
	if h.XR != nil {
		t.Composite(refKey(ref), h.XR)
	}

	for _, d := range diffs {
		t.Resource(diffKey(d), health.Of(d.Current.Raw))
	}

	for _, r := range h.Composed {
		t.Resource(refKey(r.ObjectReference), r.Health)
	}
}

// writeHealthLine writes the run's Health: line to w, or nothing when nothing
// in it is unhealthy.
func writeHealthLine(w io.Writer, c health.Counts) error {
	line := health.SummaryLine(c)
	if line == "" {
		return nil
	}

	_, err := fmt.Fprintln(w, line)

	return errors.Wrap(err, "cannot write health summary")
}
