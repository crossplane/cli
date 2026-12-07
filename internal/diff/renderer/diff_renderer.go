package renderer

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"

	dt "github.com/crossplane/cli/v2/internal/diff/result"
	"github.com/crossplane/cli/v2/internal/health"
	"github.com/crossplane/cli/v2/internal/objref"
)

// flattenGroups merges every group's diffs into a single map, for the human
// renderer's flat block. That block is only rendered for at most one input
// with an identity (see RenderDiffs), and for the composition renderer's
// identity-less reuse, so no two inputs' diffs are merged here.
// A nil group.Diffs is a safe no-op under maps.Copy.
func flattenGroups(groups []dt.XRDiffGroup) map[string]*dt.ResourceDiff {
	out := make(map[string]*dt.ResourceDiff)
	for _, g := range groups {
		maps.Copy(out, g.Diffs)
	}

	return out
}

// DiffRenderer handles rendering diffs to output.
type DiffRenderer interface {
	// RenderDiffs formats and outputs diffs, grouped by input XR, to
	// DiffOptions.Stdout. The errs parameter contains the union of resource
	// processing errors (the top-level/global error list). A structured
	// renderer includes them in its output; no renderer writes them to stderr,
	// because the processor returns them to the command, which prints them once.
	//
	// The warnings parameter carries non-fatal advisories for structured output only. Unlike errors,
	// warnings have ALREADY been written to stderr, at the moment they were raised (see
	// diffprocessor.AdvisoryCollector) — emitting them at render time instead would lose any warning
	// raised during a run that fails before rendering, and would report them out of chronological
	// order with the work that produced them. The human renderer therefore ignores this parameter.
	//
	// One kind of warning is instead derived here, from the groups: the summary of added resources
	// that could not be verified against the apiserver (see dt.DryRunWarnings). Deciding what to summarise
	// is a presentation decision, and the DryRunInfo it is built from only exists once the diffs do.
	// Every renderer writes that summary to stderr; a structured one also appends it to warnings[],
	// after the warnings passed in.
	RenderDiffs(groups []dt.XRDiffGroup, errs []dt.OutputError, warnings []dt.OutputWarning) error
}

// DefaultDiffRenderer implements the DiffRenderer interface.
type DefaultDiffRenderer struct {
	logger   logging.Logger
	diffOpts DiffOptions
}

// NewDiffRenderer creates a new DefaultDiffRenderer with the given options.
func NewDiffRenderer(logger logging.Logger, diffOpts DiffOptions) DiffRenderer {
	return &DefaultDiffRenderer{
		logger:   logger,
		diffOpts: diffOpts,
	}
}

func getKindName(d *dt.ResourceDiff) string {
	return fmt.Sprintf("%s/%s", d.Gvk.Kind, d.ResourceName)
}

// diffCounts holds the per-diff-type tally produced while rendering a list of
// diffs. outputCount is the number of diffs that actually emitted content
// (non-equal with a non-empty rendered body).
type diffCounts struct {
	added    int
	modified int
	removed  int
	equal    int
	replaced int
	output   int
}

// renderDiffList renders a flat set of diffs (sorted by kind/name) to stdout in
// the human-readable +++/~~~/--- form and returns the per-type counts. It does
// not print a summary; callers decide whether to emit a per-section or
// aggregate summary from the returned counts. Equal diffs are skipped. The
// diff whose diffKey is described, an XR whose health line was already
// printed, is marked with its tier alone.
func (r *DefaultDiffRenderer) renderDiffList(diffs map[string]*dt.ResourceDiff, described objref.Key) (diffCounts, error) {
	stdout := r.diffOpts.Stdout

	// Sort by GetKindName, which is how it's displayed to the user. The same kind and name in two
	// namespaces display alike, so GetDiffKey breaks the tie: map order must not reach the output.
	d := slices.AppendSeq(make([]*dt.ResourceDiff, 0, len(diffs)), maps.Values(diffs))
	slices.SortFunc(d, func(a, b *dt.ResourceDiff) int {
		return cmp.Or(
			cmp.Compare(getKindName(a), getKindName(b)),
			cmp.Compare(a.GetDiffKey(), b.GetDiffKey()),
		)
	})

	var counts diffCounts

	for _, diff := range d {
		resourceID := getKindName(diff)

		var header string

		// The added/modified/removed counters increment here, before the
		// content-empty check below. This relies on the invariant that a
		// non-equal ResourceDiff always renders non-empty content (its
		// LineDiffs are non-trivial by construction). If that ever ceased to
		// hold, counts.output could lag the type counters, desyncing the
		// summary line from the number of rendered blocks.
		switch diff.DiffType {
		case dt.DiffTypeAdded:
			counts.added++
			header = fmt.Sprintf("+++ %s", resourceID)
		case dt.DiffTypeRemoved:
			counts.removed++
			header = fmt.Sprintf("--- %s", resourceID)
		case dt.DiffTypeModified:
			counts.modified++
			header = fmt.Sprintf("~~~ %s", resourceID)
		case dt.DiffTypeEqual:
			counts.equal++
			// Skip rendering equal resources
			continue
		}

		if r.diffOpts.Replaced != nil && r.diffOpts.Replaced(diff) {
			counts.replaced++
			header += " (requires replacement)"
		}

		// A resource the cluster has is marked when it is not healthy.
		h := health.Of(diff.Current.Raw)
		if desc := healthDescription(h, r.diffOpts.FullMessages, r.diffOpts.WrapWidth); len(desc) > 0 {
			if described != (objref.Key{}) && diffKey(diff) == described {
				desc = []string{health.Tier(h)}
			}

			header = strings.Join(append([]string{header + " " + desc[0]}, desc[1:]...), "\n")
		}

		content := FormatDiff(diff.LineDiffs, r.diffOpts)

		if content != "" {
			if _, err := fmt.Fprintf(stdout, "%s\n%s\n---\n", header, content); err != nil {
				r.logger.Debug("Error writing diff to output", "resource", resourceID, "error", err)
				return counts, errors.Wrap(err, "failed to write diff to output")
			}

			counts.output++
		} else {
			r.logger.Debug("Empty diff content, skipping output", "resource", resourceID)
		}
	}

	return counts, nil
}

// plus returns the field-wise sum of two tallies. Used to roll up per-XR counts
// into the cross-XR total for the aggregate footer. Returning a new value
// (rather than mutating) keeps every diffCounts method a value receiver, which
// also lets String satisfy Stringer on a value passed to the logger.
func (c diffCounts) plus(other diffCounts) diffCounts {
	return diffCounts{
		added:    c.added + other.added,
		modified: c.modified + other.modified,
		removed:  c.removed + other.removed,
		equal:    c.equal + other.equal,
		replaced: c.replaced + other.replaced,
		output:   c.output + other.output,
	}
}

// String renders the tally as a single log-friendly field. Implementing
// Stringer lets callers log a diffCounts as one value ("counts", counts)
// instead of spelling out every field; fmt-based logr sinks honor it. (A
// structured-logging pass could later swap this for a logr.Marshaler to regain
// per-field queryability.)
func (c diffCounts) String() string {
	s := fmt.Sprintf("added=%d modified=%d removed=%d equal=%d", c.added, c.modified, c.removed, c.equal)
	if c.replaced > 0 {
		s += fmt.Sprintf(" replaced=%d", c.replaced)
	}

	return s + fmt.Sprintf(" output=%d", c.output)
}

// summaryLine formats a "N added, N modified, N removed" fragment, omitting
// zero categories, then " (N requires replacement)" when any diff would be
// replaced. Returns "" when there is nothing to report.
func (c diffCounts) summaryLine() string {
	parts := make([]string, 0, 3)

	if c.added > 0 {
		parts = append(parts, fmt.Sprintf("%d added", c.added))
	}

	if c.modified > 0 {
		parts = append(parts, fmt.Sprintf("%d modified", c.modified))
	}

	if c.removed > 0 {
		parts = append(parts, fmt.Sprintf("%d removed", c.removed))
	}

	line := strings.Join(parts, ", ")
	if c.replaced > 0 && line != "" {
		line += fmt.Sprintf(" (%d requires replacement)", c.replaced)
	}

	return line
}

// hasIdentity reports whether a group carries input-XR identity. The
// composition renderer reuses this renderer with identity-less groups (no
// single owning XR); those render as a flat, header-less block, preserving
// comp's output. The xr command always sets identity, producing per-XR
// sections.
func hasIdentity(g dt.XRDiffGroup) bool {
	return g.XR.Kind != "" || g.XR.Name != ""
}

// identitylessGroups wraps a flat diff map as a single group with no XR
// identity, the shape callers use when there is no single owning XR (the
// composition renderer's downstream diffs). RenderDiffs renders an
// identity-less group as a flat, header-less block. See hasIdentity.
func identitylessGroups(diffs map[string]*dt.ResourceDiff) []dt.XRDiffGroup {
	return []dt.XRDiffGroup{{Diffs: diffs}}
}

// RenderDiffs formats and prints the diffs to r.diffOpts.Stdout. It does not
// print errs; the command prints the error the processor returns.
//
// Identity-bearing groups (the xr command) render as per-input-XR sections,
// each with a header and per-section summary, followed by an aggregate footer
// when there is more than one such group. Identity-less groups (the
// composition renderer's reuse) render as a single flat block, preserving the
// pre-grouping behavior.
// The warnings parameter is intentionally unused: warnings reach humans via stderr when they are
// raised, not at render time. See the DiffRenderer interface comment.
//
// The summary of unverified additions is derived from identity-bearing groups only. An identity-less
// group is the composition renderer's internal reuse of this one (see dt.XRDiffGroup), which happens
// once per composition; that renderer writes one run-wide summary itself, so deriving one here as well
// would repeat it.
func (r *DefaultDiffRenderer) RenderDiffs(groups []dt.XRDiffGroup, errs []dt.OutputError, _ []dt.OutputWarning) error {
	r.logger.Debug("Rendering diffs to output",
		"groupCount", len(groups),
		"errorCount", len(errs),
		"useColors", r.diffOpts.UseColors,
		"compact", r.diffOpts.Compact)

	// Per-XR sections (and the aggregate footer) are only meaningful when more
	// than one input XR is present — that's what there is to disambiguate. A
	// single XR (or identity-less comp reuse) renders as a flat block, exactly
	// as before grouping was introduced.
	var xrGroups []dt.XRDiffGroup

	for _, g := range groups {
		if hasIdentity(g) {
			xrGroups = append(xrGroups, g)
		}
	}

	var err error
	if len(xrGroups) > 1 {
		err = r.renderGrouped(groups)
	} else {
		err = r.renderFlat(groups, xrGroups)
	}

	if err != nil {
		return err
	}

	return writeWarnings(r.diffOpts.Stderr, dt.XRDryRunWarnings(xrGroups))
}

// renderFlat renders a single flat block of diffs plus a "Summary:" line. This
// is the pre-grouping behavior, used for identity-less groups (comp reuse) and
// a single input XR. That XR, in xrGroups when there is one, is described
// when it or what it composes is not healthy: its health on a line before the
// diffs, its unhealthy resources without changes after them, and a Health:
// line after the summary.
func (r *DefaultDiffRenderer) renderFlat(groups, xrGroups []dt.XRDiffGroup) error {
	stdout := r.diffOpts.Stdout
	full := r.diffOpts.FullMessages
	width := r.diffOpts.WrapWidth
	diffs := flattenGroups(groups)

	var head, block, healthLine string

	var described objref.Key

	if len(xrGroups) == 1 {
		owned, counts, err := runHealth(r.diffOpts, composedCounts(groups))
		if err != nil {
			return err
		}

		i := slices.IndexFunc(groups, hasIdentity)
		g := groups[i]
		if desc := healthDescription(g.Health.XR, full, width); len(desc) > 0 {
			desc[0] = "XR: " + groupTitle(g) + " " + desc[0]
			head = joinLines(desc) + "\n"
			described = refKey(g.XR)
		}

		block = joinLines(ownedBlock(g.Health, owned[i], g.Diffs, full, width))
		healthLine = joinLines([]string{health.SummaryLine(counts)})
	}

	if err := write(stdout, head); err != nil {
		return err
	}

	counts, err := r.renderDiffList(diffs, described)
	if err != nil {
		return err
	}

	r.logger.Debug("Diff rendering complete", "counts", counts)

	summary := ""
	if counts.output > 0 {
		summary = counts.summaryLine()
	}

	// The block, Summary and Health lines are separated by blank lines from
	// whatever precedes them. head ends in its own blank line, so the first
	// needs none after it.
	written := counts.output > 0
	for _, s := range []string{block, summaryText(summary), healthLine} {
		if s == "" || s == "\n" {
			continue
		}

		if written {
			s = "\n" + s
		}

		if err := write(stdout, s); err != nil {
			return err
		}

		written = true
	}

	return nil
}

// summaryText returns the "Summary:" line for line, or "" when it is empty.
func summaryText(line string) string {
	if line == "" {
		return ""
	}

	return "Summary: " + line + "\n"
}

// groupTitle names a group's XR, e.g. "XNetwork/prod/net". The namespace is
// part of the identity: same-named XRs in different namespaces are distinct.
func groupTitle(g dt.XRDiffGroup) string {
	if g.XR.Namespace != "" {
		return g.XR.Kind + "/" + g.XR.Namespace + "/" + g.XR.Name
	}

	return g.XR.Kind + "/" + g.XR.Name
}

// renderGrouped renders each group as a per-input-XR section (header + diffs +
// per-section summary, or an inline error / "No changes."), then an aggregate
// footer. Only called when there is more than one input XR (a single XR renders
// flat), so the footer always applies. Sections are emitted in input order.
func (r *DefaultDiffRenderer) renderGrouped(groups []dt.XRDiffGroup) error {
	stdout := r.diffOpts.Stdout

	var (
		total       diffCounts
		xrCount     int
		unchangedXR int
		errorXR     int
	)

	owned, healthCounts, err := runHealth(r.diffOpts, composedCounts(groups))
	if err != nil {
		return err
	}

	for i, g := range groups {
		// An identity-less group (should not normally be mixed in here) has no
		// owning XR to head a section, so fold its diffs into the aggregate
		// without a header or per-section summary.
		if !hasIdentity(g) {
			counts, err := r.renderDiffList(g.Diffs, objref.Key{})
			if err != nil {
				return err
			}

			total = total.plus(counts)

			continue
		}

		xrCount++

		counts, err := r.renderSection(g, owned[i])
		if err != nil {
			return err
		}

		total = total.plus(counts)

		switch {
		case g.Err != nil:
			errorXR++
		case counts.output == 0:
			unchangedXR++
		}
	}

	if err := r.renderAggregateFooter(xrCount, total, unchangedXR, errorXR); err != nil {
		return err
	}

	return writeHealthLine(stdout, healthCounts)
}

// renderSection renders one input XR's section: its header and health, then
// its error, or its diffs, unhealthy resources without changes and summary,
// or "No changes." with those resources. It returns the section's counts,
// zero for an errored XR. Its unhealthy resources are those of g's composed
// at the indexes in owned, the ones its section lists in the run's health.
func (r *DefaultDiffRenderer) renderSection(g dt.XRDiffGroup, owned []int) (diffCounts, error) {
	stdout := r.diffOpts.Stdout

	if _, err := fmt.Fprintf(stdout, "=== %s ===\n\n", groupTitle(g)); err != nil {
		return diffCounts{}, errors.Wrap(err, "failed to write XR section header")
	}

	var described objref.Key
	if s := joinLines(healthDescription(g.Health.XR, r.diffOpts.FullMessages, r.diffOpts.WrapWidth)); s != "" {
		if err := write(stdout, s+"\n"); err != nil {
			return diffCounts{}, err
		}

		described = refKey(g.XR)
	}

	if g.Err != nil {
		if _, err := fmt.Fprintf(stdout, "Error: %s\n\n", g.Err.Message); err != nil {
			return diffCounts{}, errors.Wrap(err, "failed to write XR error")
		}

		return diffCounts{}, nil
	}

	counts, err := r.renderDiffList(g.Diffs, described)
	if err != nil {
		return counts, err
	}

	block := joinLines(ownedBlock(g.Health, owned, g.Diffs, r.diffOpts.FullMessages, r.diffOpts.WrapWidth))

	if counts.output == 0 {
		if _, err := fmt.Fprintf(stdout, "No changes.\n\n"); err != nil {
			return counts, errors.Wrap(err, "failed to write no-changes message")
		}

		if block != "" {
			return counts, write(stdout, block+"\n")
		}

		return counts, nil
	}

	if block != "" {
		if err := write(stdout, "\n"+block); err != nil {
			return counts, err
		}
	}

	if line := counts.summaryLine(); line != "" {
		if _, err := fmt.Fprintf(stdout, "\nSummary: %s\n\n", line); err != nil {
			return counts, errors.Wrap(err, "failed to write section summary")
		}
	}

	return counts, nil
}

// renderAggregateFooter writes the cross-XR totals line shown when more than one
// input XR was diffed.
func (r *DefaultDiffRenderer) renderAggregateFooter(xrCount int, total diffCounts, unchangedXR, errorXR int) error {
	line := total.summaryLine()
	if line == "" {
		line = "no changes"
	}

	var qualifiers []string
	if unchangedXR > 0 {
		qualifiers = append(qualifiers, fmt.Sprintf("%d unchanged", unchangedXR))
	}

	if errorXR > 0 {
		qualifiers = append(qualifiers, fmt.Sprintf("%d error", errorXR))
	}

	suffix := ""
	if len(qualifiers) > 0 {
		suffix = fmt.Sprintf(" (%s)", strings.Join(qualifiers, ", "))
	}

	if _, err := fmt.Fprintf(r.diffOpts.Stdout, "%s\nTotal: %s across %d XRs%s\n",
		strings.Repeat("=", 80), line, xrCount, suffix); err != nil {
		return errors.Wrap(err, "failed to write aggregate footer")
	}

	return nil
}
