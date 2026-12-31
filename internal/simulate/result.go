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

package simulate

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"

	"github.com/crossplane/cli/v2/internal/health"
	"github.com/crossplane/cli/v2/internal/objref"
	"github.com/crossplane/cli/v2/internal/plan"
	"github.com/crossplane/cli/v2/internal/plural"
)

// CompositeStatus is the outcome of simulating one composite resource.
type CompositeStatus string

// The statuses a composite can have.
const (
	CompositeChanged   CompositeStatus = "changed"
	CompositeUnchanged CompositeStatus = "unchanged"
	CompositeError     CompositeStatus = "error"
	// CompositeDeferred means the composite is pinned to a composition
	// revision, so applying changes nothing for it yet.
	CompositeDeferred CompositeStatus = "deferred"
	// CompositeSkipped means the composite was not simulated, for Reason.
	CompositeSkipped CompositeStatus = "skipped"
	// CompositeUnknown means the engine reported a status this version does
	// not recognize.
	CompositeUnknown CompositeStatus = "unknown"
)

// CompositeReason is why a composite was deferred or skipped.
type CompositeReason string

const (
	// CompositeReasonManualPolicy means the composite has a Manual
	// compositionUpdatePolicy and is pinned to a revision by a
	// compositionRevisionRef: its own or, for a claim naming none, its
	// composite resource's.
	CompositeReasonManualPolicy CompositeReason = "manualPolicy"
	// CompositeReasonRevisionSelectorMismatch means the composite's
	// compositionRevisionSelector does not match the changed revision.
	CompositeReasonRevisionSelectorMismatch CompositeReason = "revisionSelectorMismatch"
	// CompositeReasonDeleting means the composite is being deleted.
	CompositeReasonDeleting CompositeReason = "deleting"
	// CompositeReasonUnknown means the engine filtered the composite for a
	// reason this version does not recognize.
	CompositeReasonUnknown CompositeReason = "unknown"
)

// CompositeResult is the per-composite outcome of a simulate run.
type CompositeResult struct {
	Ref    plan.ResourceRef `json:"ref"`
	Status CompositeStatus  `json:"status"`
	// Reason is the machine-readable reason a composite was deferred or
	// skipped: manualPolicy, revisionSelectorMismatch, deleting or unknown.
	Reason CompositeReason `json:"reason,omitempty"`
	// Detail elaborates on Reason, e.g. the pinned revision.
	Detail string `json:"detail,omitempty"`
	// Pinned marks a composite whose Manual compositionUpdatePolicy pins it
	// to a composition revision. With status deferred it was not simulated;
	// with any other status it was simulated anyway, under --include-pinned
	// or rendered against its pinned revision (see Detail).
	Pinned bool `json:"pinned,omitempty"`
	// Supplied marks a composite from --resource-file rather than
	// discovered from the cluster. One the cluster lacks would be created by
	// applying it, so it is not counted in RevisionImpact.RepointedComposites.
	Supplied bool `json:"supplied,omitempty"`
	// Composition is the Composition whose change reaches this composite,
	// set only for a composition simulate run.
	Composition *plan.ResourceRef `json:"composition,omitempty"`
	// ComposedBy references the parent composite of a nested XR; nil for a
	// top-level XR.
	ComposedBy *plan.ResourceRef `json:"composedBy,omitempty"`
	// Health is the live composite's health before apply, which is distinct
	// from Status, the simulated outcome; nil when the cluster has no such
	// composite, or it was not simulated.
	Health *health.Health `json:"health,omitempty"`
	// Unhealthy lists the composed resources, nested composites and theirs
	// included, that are live, not healthy, and have no plan in the run (so
	// no health of their own to show). A nested composite with an entry and
	// health of its own lists what it composes there instead, and its
	// parent lists neither it nor that.
	Unhealthy []UnhealthyResource `json:"unhealthy,omitempty"`
}

// UnhealthyResource is a composed resource that is not healthy before apply.
type UnhealthyResource struct {
	Ref plan.ResourceRef `json:"ref"`
	// Via is the nested composite that directly composes the resource; nil
	// when the listing composite does.
	Via    *plan.ResourceRef `json:"via,omitempty"`
	Health *health.Health    `json:"health"`
}

// Error is an error from a simulate run, optionally anchored to a resource.
type Error struct {
	Ref                *plan.ResourceRef   `json:"ref,omitempty"`
	Message            string              `json:"message"`
	ValidationFailures []ValidationFailure `json:"validationFailures,omitempty"`
}

// ValidationFailure is one resource that failed schema validation.
type ValidationFailure struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	// Status is the validator's outcome, e.g. invalid or missingSchema.
	Status string                 `json:"status"`
	Errors []FieldValidationError `json:"errors,omitempty"`
}

// FieldValidationError is one field-level validation error.
type FieldValidationError struct {
	// Type categorizes the error: schema, cel, unknownField or defaulting.
	Type    string `json:"type"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
	Value   any    `json:"value,omitempty"`
}

// Warning is an advisory that did not fail the run.
type Warning struct {
	Message string            `json:"message"`
	Context map[string]string `json:"context,omitempty"`
}

// CompositionResult is the outcome for one changed Composition.
type CompositionResult struct {
	Ref            plan.ResourceRef `json:"ref"`
	RevisionImpact *RevisionImpact  `json:"revisionImpact,omitempty"`
	// ImpactAnalysisSkipped means the composites that would adopt the
	// Composition's revision were deliberately not simulated, so no
	// changed, unchanged or error verdict exists for them, except composites
	// from --resource-file (CompositeResult.Supplied), which are rendered
	// regardless. Composites the revision would not reach are still listed in
	// Result.Composites.
	ImpactAnalysisSkipped bool `json:"impactAnalysisSkipped,omitempty"`
}

// RevisionImpact says whether applying a Composition creates a revision, and
// which composites would adopt it.
type RevisionImpact struct {
	// ChangeScope is none, metadata or spec.
	ChangeScope         string `json:"changeScope"`
	CreatesRevision     bool   `json:"createsRevision"`
	RepointedComposites int    `json:"repointedComposites"`
	// PredictedRevision is the revision's predicted name; empty when it
	// cannot be predicted.
	PredictedRevision string `json:"predictedRevision,omitempty"`
}

// Result is the serialized form of a simulate run, for -o json|yaml:
// plan.Result plus the composites, compositions, errors, warnings and notes a
// diff run has. Its summary serializes as plan.Result's Summary plus a deferred count taken from
// Composites.
type Result struct {
	plan.Result

	Composites   []CompositeResult   `json:"composites,omitempty"`
	Compositions []CompositionResult `json:"compositions,omitempty"`
	Errors       []Error             `json:"errors,omitempty"`
	Warnings     []Warning           `json:"warnings,omitempty"`
	// Notes are statements about how the result was produced, e.g. that the
	// provider plans did not run.
	Notes []string `json:"notes,omitempty"`

	// run is the run's health the assembler resolved Unhealthy from; nil
	// for a Result it didn't build.
	run *health.Run
}

// NewResult assembles the Result for the given plans and
// composites; errs marks the result errored.
func NewResult(plans []*plan.ResourcePlan, composites []CompositeResult, errs []Error) Result {
	res := Result{Result: plan.NewResult(plans), Composites: composites, Errors: errs}
	res.Errored = res.Errored || len(errs) > 0
	return res
}

// Deferred counts the composites pinned to a composition revision, which
// applying changes nothing for. It does not count as a change.
func (r Result) Deferred() int {
	n := 0
	for _, c := range r.Composites {
		if c.Status == CompositeDeferred {
			n++
		}
	}
	return n
}

// Health counts the unhealthy composites, and the other resources by health
// state, from Composites and Plans. A resource counts once, under the state
// its first live copy reports, matched across API versions.
func (r Result) Health() plan.HealthSummary {
	c := r.healthRun().Counts
	return plan.HealthSummary{Composites: c.UnhealthyComposites, Failing: c.Failing, NotReady: c.NotReady, Paused: c.Paused}
}

// healthRun returns the run's health: the Run the assembler stored, else one
// built from Composites and Plans. Each Unhealthy list is already resolved,
// which Build leaves as it is, so this matches the Run the assembler built
// them from. A composite with no health of its own here (one not simulated)
// isn't added as a composite, so it counts as a resource where its parent
// lists it, if anywhere.
func (r Result) healthRun() health.Run {
	if r.run != nil {
		return *r.run
	}
	composites := make([]health.Composite, len(r.Composites))
	for i, c := range r.Composites {
		composites[i] = health.Composite{Key: healthKey(c.Ref), Health: c.Health}
		for _, u := range c.Unhealthy {
			composites[i].Composed = append(composites[i].Composed, health.Item{ID: healthKey(u.Ref), Health: u.Health})
		}
	}
	return health.Build(composites, planItems(r.Plans))
}

// planItems returns plans as the resources a run shows itself.
func planItems(plans []*plan.ResourcePlan) []health.Item {
	items := make([]health.Item, len(plans))
	for i, p := range plans {
		items[i] = health.Item{ID: healthKey(p.ResourceRef()), Health: p.Health}
	}
	return items
}

// Failing reports whether a composite or any resource in r is failing, which
// sets exit bit 4.
func (r Result) Failing() bool {
	return r.healthRun().Failing
}

// HealthLine returns the Health: line summarizing r, or "" when nothing in
// it is unhealthy. Its XRs are the composites with health of their own, each
// once.
func (r Result) HealthLine() string {
	return health.SummaryLine(r.healthRun().Counts)
}

// healthKey identifies ref across API versions.
func healthKey(ref plan.ResourceRef) objref.Key {
	return objref.KeyOf(ref.APIVersion, ref.Kind, ref.Namespace, ref.Name)
}

// MarshalJSON writes the result with summary, composites and compositions
// ahead of the plans, which can be long, and with the deferred and health
// counts inside summary (the health ones under summary.health). YAML goes
// through it too. Decoding needs no counterpart: summary decodes into
// Result.Summary, Deferred is counted from Composites, and Health from
// Composites and Plans.
func (r Result) MarshalJSON() ([]byte, error) {
	type summary struct {
		plan.Summary

		Health   plan.HealthSummary `json:"health"`
		Deferred int                `json:"deferred"`
	}
	return json.Marshal(struct {
		FormatVersion string               `json:"formatVersion"`
		Errored       bool                 `json:"errored"`
		Summary       summary              `json:"summary"`
		Composites    []CompositeResult    `json:"composites,omitempty"`
		Compositions  []CompositionResult  `json:"compositions,omitempty"`
		Plans         []*plan.ResourcePlan `json:"plans"`
		Errors        []Error              `json:"errors,omitempty"`
		Warnings      []Warning            `json:"warnings,omitempty"`
		Notes         []string             `json:"notes,omitempty"`
	}{
		FormatVersion: r.FormatVersion,
		Errored:       r.Errored,
		Summary:       summary{Summary: r.Summary, Health: r.Health(), Deferred: r.Deferred()},
		Composites:    r.Composites,
		Compositions:  r.Compositions,
		Plans:         r.Plans,
		Errors:        r.Errors,
		Warnings:      r.Warnings,
		Notes:         r.Notes,
	})
}

// A Renderer writes a simulate result to w in one output format.
type Renderer interface {
	Render(w io.Writer, r Result) error
}

// RenderOptions configures how NewRendererWithOptions formats a Result.
type RenderOptions struct {
	// FullMessages prints health condition messages in full, wrapped, rather
	// than cut to one line.
	FullMessages bool
	// MinimizeComposition collapses each changed Composition to its header,
	// health lines, and revision impact note in plan format.
	MinimizeComposition bool
}

// NewRenderer returns the Renderer for the given output format: one of
// plan.FormatPlan, plan.FormatJSON or plan.FormatYAML.
// With fullMessages the plan format prints health condition messages in full,
// wrapped, rather than cut to one line; the structured formats always carry
// them in full.
func NewRenderer(format string, fullMessages bool) (Renderer, error) {
	return NewRendererWithOptions(format, RenderOptions{FullMessages: fullMessages})
}

// NewRendererWithOptions returns the Renderer for the given output format
// configured with opts.
func NewRendererWithOptions(format string, opts RenderOptions) (Renderer, error) {
	switch format {
	case plan.FormatPlan:
		return planRenderer{
			fullMessages:        opts.FullMessages,
			minimizeComposition: opts.MinimizeComposition,
		}, nil
	case plan.FormatJSON:
		return jsonRenderer{}, nil
	case plan.FormatYAML:
		return yamlRenderer{}, nil
	}
	return nil, errors.Errorf("unknown output format %q", format)
}

// jsonRenderer renders the Result as indented JSON.
type jsonRenderer struct{}

// Render writes the result to w as JSON.
func (jsonRenderer) Render(w io.Writer, r Result) error {
	out, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return errors.Wrap(err, "cannot marshal plans to JSON")
	}
	_, err = fmt.Fprintln(w, string(out))
	return err
}

// yamlRenderer renders the Result as YAML.
type yamlRenderer struct{}

// Render writes the result to w as YAML.
func (yamlRenderer) Render(w io.Writer, r Result) error {
	out, err := yaml.Marshal(r)
	if err != nil {
		return errors.Wrap(err, "cannot marshal plans to YAML")
	}
	_, err = fmt.Fprint(w, string(out))
	return err
}

// planRenderer renders the human-readable plan format: a header and change
// tree per resource, then a summary with warnings, then any Notes. When any
// plan or composite names a composite, plans print grouped under an
// "XR: Kind.group name" header. A Composition's revision impact prints as
// one line under its plan. What is not healthy before apply is marked where
// it is listed, and summarized after the "Plan:" line. Run-level Errors and
// Warnings are not printed; the command reports them on stderr.
type planRenderer struct {
	// fullMessages prints health condition messages in full.
	fullMessages bool
	// minimizeComposition collapses each changed Composition to one line.
	minimizeComposition bool
}

// Render writes the result to w in the human-readable plan format.
func (pr planRenderer) Render(w io.Writer, r Result) error {
	impacts := revisionImpactLines(r.Compositions, r.Composites)
	if len(r.Composites) == 0 && !slices.ContainsFunc(r.Plans, func(p *plan.ResourcePlan) bool { return p.Composite != nil }) {
		for _, p := range r.Plans {
			plan.RenderPlanWithOptions(w, p, impacts[p.ResourceRef()], pr.planOptions(p))
		}
	} else {
		pr.renderGrouped(w, r, impacts)
	}
	plan.RenderSummaryLine(w, r.Summary)
	if line := r.HealthLine(); line != "" {
		_, _ = fmt.Fprintln(w, line)
	}
	if d := r.Deferred(); d > 0 {
		_, _ = fmt.Fprintf(w, "%s deferred (pinned to a composition revision).\n", plural.Format(d, "composite resource", "composite resources"))
	}
	plan.RenderSummaryWarnings(w, r.Plans, r.Summary)
	if len(r.Notes) > 0 {
		_, _ = fmt.Fprintln(w)
		for _, n := range r.Notes {
			_, _ = fmt.Fprintf(w, "Note: %s\n", n)
		}
	}
	return nil
}

func (pr planRenderer) planOptions(p *plan.ResourcePlan) plan.RenderOptions {
	gvk := p.GroupVersionKind()
	return plan.RenderOptions{
		FullMessages: pr.fullMessages,
		Minimize:     pr.minimizeComposition && gvk.Group == "apiextensions.crossplane.io" && gvk.Kind == "Composition",
	}
}

// revisionImpactLines returns, per Composition, the line saying whether
// applying it creates a CompositionRevision and how many composites would
// adopt it, and whether their impact went unanalyzed. A Composition with
// neither to say has no line. A skip names the composites from
// --resource-file that were rendered regardless.
func revisionImpactLines(comps []CompositionResult, composites []CompositeResult) map[plan.ResourceRef]string {
	supplied := map[plan.ResourceRef]int{}
	for _, c := range composites {
		if c.Supplied && c.Composition != nil && c.Status != CompositeSkipped && c.Status != CompositeDeferred {
			supplied[*c.Composition]++
		}
	}
	lines := map[plan.ResourceRef]string{}
	for _, c := range comps {
		var parts []string
		switch ri := c.RevisionImpact; {
		case ri == nil:
		case ri.CreatesRevision:
			parts = append(parts, fmt.Sprintf("Applying this creates a new CompositionRevision, which %s would adopt.", plural.Format(ri.RepointedComposites, "composite", "composites")))
		default:
			parts = append(parts, "Applying this creates no new CompositionRevision.")
		}
		switch n := supplied[c.Ref]; {
		case !c.ImpactAnalysisSkipped:
		case n > 0:
			parts = append(parts, fmt.Sprintf("Impact analysis skipped for the cluster's composites; %s from --resource-file rendered.", plural.Format(n, "composite", "composites")))
		default:
			parts = append(parts, "Impact analysis skipped.")
		}
		if len(parts) > 0 {
			lines[c.Ref] = strings.Join(parts, " ")
		}
	}
	return lines
}

// renderGrouped prints ungrouped plans first, then each composite (in
// Composites order, then any only plans name) with its plans indented
// beneath. A composite's own plan is omitted when it is a no-op.
func (pr planRenderer) renderGrouped(w io.Writer, r Result, impacts map[plan.ResourceRef]string) {
	var refs []plan.ResourceRef
	byRef := map[plan.ResourceRef][]*plan.ResourcePlan{}
	status := map[plan.ResourceRef]CompositeResult{}
	for _, c := range r.Composites {
		if _, ok := status[c.Ref]; !ok {
			refs = append(refs, c.Ref)
		}
		status[c.Ref] = c
	}
	for _, p := range r.Plans {
		if p.Composite == nil {
			plan.RenderPlanWithOptions(w, p, impacts[p.ResourceRef()], pr.planOptions(p))
			continue
		}
		ref := *p.Composite
		if _, ok := status[ref]; !ok {
			if _, seen := byRef[ref]; !seen {
				refs = append(refs, ref)
			}
		}
		byRef[ref] = append(byRef[ref], p)
	}

	for _, ref := range refs {
		pr.renderComposite(w, status[ref], ref, byRef[ref])
	}
}

// renderComposite prints one composite's header, its deferral or skip note,
// and its plans indented beneath, then the resources it composes that are not
// healthy and have no plan.
func (pr planRenderer) renderComposite(w io.Writer, c CompositeResult, ref plan.ResourceRef, plans []*plan.ResourcePlan) {
	h := compositeHeader(c, ref)
	desc := health.Lines(c.Health, pr.fullMessages)
	if len(desc) > 0 {
		h += " " + desc[0]
	}
	_, _ = fmt.Fprintln(w, h)
	for _, l := range desc[min(1, len(desc)):] {
		_, _ = fmt.Fprintf(w, "    %s\n", l)
	}
	if c.ComposedBy != nil {
		gvk := schema.FromAPIVersionAndKind(c.ComposedBy.APIVersion, c.ComposedBy.Kind)
		name := c.ComposedBy.Name
		if c.ComposedBy.Namespace != "" {
			name = c.ComposedBy.Namespace + "/" + name
		}
		_, _ = fmt.Fprintf(w, "    ↳ composed by %s.%s %s\n", gvk.Kind, gvk.Group, name)
	}
	switch c.Status {
	case CompositeDeferred:
		pinned := "Pinned to a composition revision"
		if c.Detail != "" {
			pinned += " (" + c.Detail + ")"
		}
		_, _ = fmt.Fprintf(w, "    %s; apply changes nothing until the\n", pinned)
		_, _ = fmt.Fprintln(w, "    revision advances. Rerun with --include-pinned to preview that moment.")
	case CompositeSkipped, CompositeChanged, CompositeUnchanged, CompositeUnknown:
		if c.Detail != "" {
			_, _ = fmt.Fprintf(w, "    %s\n", c.Detail)
		}
	case CompositeError:
	}
	var block strings.Builder
	for _, p := range plans {
		if p.Action == plan.ActionNoOp && p.Error == "" && p.ResourceRef() == ref {
			continue
		}
		if p.ResourceRef() == ref {
			// The header already describes the composite's health.
			own := *p
			own.Health = nil
			p = &own
		}
		plan.RenderPlan(&block, p, "", pr.fullMessages)
	}
	if lines := unhealthyBlock(c.Unhealthy, plans, pr.fullMessages); len(lines) > 0 {
		_, _ = fmt.Fprintln(&block, strings.Join(lines, "\n"))
		_, _ = fmt.Fprintln(&block)
	}
	for line := range strings.Lines(block.String()) {
		if line != "\n" {
			line = "  " + line
		}
		_, _ = fmt.Fprint(w, line)
	}
	if block.Len() == 0 {
		_, _ = fmt.Fprintln(w)
	}
}

// unhealthyBlock returns the lines listing a composite's resources that are
// not healthy and have no plan, or nil when there are none. A resource a
// nested composite composes is nested under that composite's line: its own,
// or, when the composite has a plan in plans, one naming it.
func unhealthyBlock(unhealthy []UnhealthyResource, plans []*plan.ResourcePlan, full bool) []string {
	if len(unhealthy) == 0 {
		return nil
	}
	listed := map[objref.Key]string{}
	for _, p := range plans {
		listed[healthKey(p.ResourceRef())] = displayName(p.ResourceRef())
	}
	items := make([]health.Item, 0, len(unhealthy))
	for _, u := range unhealthy {
		it := health.Item{ID: healthKey(u.Ref), Name: displayName(u.Ref), Health: u.Health}
		if u.Via != nil {
			it.Via, it.ViaName = healthKey(*u.Via), displayName(*u.Via)
		}
		items = append(items, it)
	}
	return health.Block(items, listed, full)
}

// displayName returns e.g. "XNetwork.example.org prod/network", as a plan's
// header names its resource.
func displayName(ref plan.ResourceRef) string {
	gvk := schema.FromAPIVersionAndKind(ref.APIVersion, ref.Kind)
	name := ref.Name
	if ref.Namespace != "" {
		name = ref.Namespace + "/" + name
	}
	return gvk.Kind + "." + gvk.Group + " " + name
}

// compositeHeader returns e.g. "XR: XNetwork.example.org prod-network".
func compositeHeader(c CompositeResult, ref plan.ResourceRef) string {
	h := "XR: " + displayName(ref)
	switch c.Status {
	case CompositeDeferred:
		h += " (deferred)"
	case CompositeSkipped:
		h += " (skipped"
		if c.Reason != "" {
			h += ": " + string(c.Reason)
		}
		h += ")"
	case CompositeChanged, CompositeUnchanged, CompositeError, CompositeUnknown:
	}
	if c.Pinned && c.Detail == "" && c.Status != CompositeDeferred {
		h += " (pinned)"
	}
	if c.Supplied {
		h += " (from --resource-file)"
	}
	return h
}
