package renderer

import (
	"fmt"
	"io"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	dt "github.com/crossplane/cli/v2/internal/diff/result"
	"github.com/crossplane/cli/v2/internal/health"
	"github.com/crossplane/cli/v2/internal/objref"
)

// refKey identifies ref across API versions.
func refKey(ref corev1.ObjectReference) objref.Key {
	return objref.KeyOf(ref.APIVersion, ref.Kind, ref.Namespace, ref.Name)
}

// diffKey identifies d's resource across API versions.
func diffKey(d *dt.ResourceDiff) objref.Key {
	return objref.KeyOf(d.Gvk.GroupVersion().String(), d.Gvk.Kind, d.Namespace, d.ResourceName)
}

// refName returns how the diff list names ref, e.g. "Bucket/my-bucket".
func refName(ref corev1.ObjectReference) string {
	return ref.Kind + "/" + ref.Name
}

// ownedBlock returns the lines listing the resources of h.Composed at the
// indexes in owned, the unhealthy ones its entry lists in the run's health,
// that have no changes in diffs, or nil when there is nothing. A resource a
// nested composite composes is nested under that composite, as in plan
// output.
func ownedBlock(h dt.CompositeHealth, owned []int, diffs map[string]*dt.ResourceDiff, full bool, width int) []string {
	listed := listedDiffs(diffs)

	var items []health.Item

	for _, j := range owned {
		r := h.Composed[j]
		if listed[refKey(r.ObjectReference)] != "" {
			continue
		}

		items = append(items, blockItem(r))
	}

	return health.Block(items, listed, full, width)
}

// listedDiffs returns, by key, how the diff list names each resource in diffs
// with changes.
func listedDiffs(diffs map[string]*dt.ResourceDiff) map[objref.Key]string {
	listed := map[objref.Key]string{}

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

// runHealth returns, for a run of composites where composed[i] is the number
// of composed resources composite i has in the report, which of them each
// lists and the Health: line's counts, from opts.Health. When it is nil no
// composite lists any and the counts are zero, so no Health: line prints. It
// returns an error when opts.Health is not for that many composites, or lists
// a composed resource a composite does not have.
func runHealth(opts DiffOptions, composed []int) ([][]int, health.Counts, error) {
	n := len(composed)
	if opts.Health == nil {
		return make([][]int, n), health.Counts{}, nil
	}

	if len(opts.Health.Owned) != n {
		return nil, health.Counts{}, errors.Errorf("run's health has %d composites, but the report has %d", len(opts.Health.Owned), n)
	}

	for i, owned := range opts.Health.Owned {
		for _, j := range owned {
			if j < 0 || j >= composed[i] {
				return nil, health.Counts{}, errors.Errorf("run's health lists composed resource %d of composite %d, but the report has %d", j, i, composed[i])
			}
		}
	}

	return opts.Health.Owned, opts.Health.Counts, nil
}

// composedCounts returns the number of composed resources each of groups has.
func composedCounts(groups []dt.XRDiffGroup) []int {
	counts := make([]int, len(groups))
	for i, g := range groups {
		counts[i] = len(g.Health.Composed)
	}

	return counts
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
// line of health.Lines, with any wrapped message indented four spaces beneath
// it so each line fits a total line width of width.
func healthDescription(h *health.Health, full bool, width int) []string {
	lines := health.Lines(h, full, health.MessageWidth(width, 4))
	for i := 1; i < len(lines); i++ {
		lines[i] = "    " + lines[i]
	}

	return lines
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
