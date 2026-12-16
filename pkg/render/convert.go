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

package render

import (
	"cmp"
	"slices"

	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
	"github.com/crossplane/function-sdk-go/resource"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	corev1 "k8s.io/api/core/v1"
	kunstructured "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/kube-openapi/pkg/spec3"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource/unstructured/composed"
	ucomposite "github.com/crossplane/crossplane-runtime/v2/pkg/resource/unstructured/composite"

	opsv1alpha1 "github.com/crossplane/crossplane/apis/v2/ops/v1alpha1"

	renderv1alpha1 "github.com/crossplane/cli/v2/proto/render/v1alpha1"
)

// BuildCompositeRequest builds a RenderRequest for a composite resource from
// the supplied inputs and function addresses.
func BuildCompositeRequest(in CompositionInputs) (*renderv1alpha1.RenderRequest, error) {
	xrStruct, err := resource.AsStruct(in.CompositeResource)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert composite resource to protobuf")
	}

	compStruct, err := asStructFromTyped(in.Composition)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert Composition to protobuf")
	}

	fnInputs := make([]*renderv1alpha1.FunctionInput, 0, len(in.FunctionAddrs))
	for name, addr := range in.FunctionAddrs {
		fnInputs = append(fnInputs, &renderv1alpha1.FunctionInput{
			Name:    name,
			Address: addr,
		})
	}

	observedStructs, err := composedToStructs(filterObservedXR(in.ObservedResources, in.CompositeResource))
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert observed resources to protobuf")
	}

	requiredStructs, err := unstructuredToStructs(in.RequiredResources)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert required resources to protobuf")
	}

	credStructs, err := secretsToStructs(in.FunctionCredentials)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert credentials to protobuf")
	}

	schemaStructs, err := schemasToStructs(in.RequiredSchemas)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert required schemas to protobuf")
	}

	var xrdStruct *structpb.Struct
	if in.XRD != nil {
		xrdStruct, err = resource.AsStruct(in.XRD)
		if err != nil {
			return nil, errors.Wrap(err, "cannot convert XRD to protobuf")
		}
	}

	return &renderv1alpha1.RenderRequest{
		Meta: &renderv1alpha1.RequestMeta{},
		Input: &renderv1alpha1.RenderRequest_Composite{
			Composite: &renderv1alpha1.CompositeInput{
				CompositeResource:           xrStruct,
				Composition:                 compStruct,
				Functions:                   fnInputs,
				ObservedResources:           observedStructs,
				RequiredResources:           requiredStructs,
				RequiredSchemas:             schemaStructs,
				Credentials:                 credStructs,
				CompositeResourceDefinition: xrdStruct,
			},
		},
	}, nil
}

// ParseCompositeResponse converts a CompositeOutput into Outputs for the CLI.
func ParseCompositeResponse(out *renderv1alpha1.CompositeOutput) (CompositionOutputs, error) {
	xr := ucomposite.New()
	if s := out.GetCompositeResource(); s != nil {
		if err := resource.AsObject(s, xr); err != nil {
			return CompositionOutputs{}, errors.Wrap(err, "cannot convert composite resource from protobuf")
		}
	}

	cds := make([]composed.Unstructured, 0, len(out.GetComposedResources()))
	for _, s := range out.GetComposedResources() {
		cd := composed.New()
		if err := resource.AsObject(s, cd); err != nil {
			return CompositionOutputs{}, errors.Wrap(err, "cannot convert composed resource from protobuf")
		}
		cds = append(cds, *cd)
	}

	// Wrap each deleted resource so it can't be mistaken for a composed one.
	dels := make([]kunstructured.Unstructured, 0, len(out.GetDeletedResources()))
	for _, s := range out.GetDeletedResources() {
		dels = append(dels, kunstructured.Unstructured{Object: map[string]any{
			"apiVersion": OutputGroup + "/v1beta1",
			"kind":       "DeletedResource",
			"resource":   s.AsMap(),
		}})
	}

	events := slices.Clone(out.GetEvents())
	slices.SortFunc(events, func(a, b *renderv1alpha1.Event) int {
		return cmp.Or(
			cmp.Compare(a.GetType(), b.GetType()),
			cmp.Compare(a.GetReason(), b.GetReason()),
			cmp.Compare(a.GetMessage(), b.GetMessage()),
		)
	})

	results := make([]kunstructured.Unstructured, 0, len(events))
	for _, ev := range events {
		results = append(results, kunstructured.Unstructured{Object: map[string]any{
			"apiVersion": "render.crossplane.io/v1beta1",
			"kind":       "Result",
			"severity":   ev.GetType(),
			"reason":     ev.GetReason(),
			"message":    ev.GetMessage(),
		}})
	}

	rrs := make([]*fnv1.ResourceSelector, len(out.GetRequiredResources()))
	for i, s := range out.GetRequiredResources() {
		rs := &fnv1.ResourceSelector{}
		if err := messageFromStruct(rs, s); err != nil {
			return CompositionOutputs{}, errors.Wrap(err, "cannot convert resource selectors from structs")
		}
		rrs[i] = rs
	}

	rss := make([]*fnv1.SchemaSelector, len(out.GetRequiredSchemas()))
	for i, s := range out.GetRequiredSchemas() {
		ss := &fnv1.SchemaSelector{}
		if err := messageFromStruct(ss, s); err != nil {
			return CompositionOutputs{}, errors.Wrap(err, "cannot convert schema selectors from structs")
		}
		rss[i] = ss
	}

	return CompositionOutputs{
		CompositeResource: xr,
		ComposedResources: cds,
		DeletedResources:  dels,
		Results:           results,
		RequiredResources: rrs,
		RequiredSchemas:   rss,
	}, nil
}

func messageFromStruct(m proto.Message, s *structpb.Struct) error {
	bs, err := s.MarshalJSON()
	if err != nil {
		return errors.Wrap(err, "cannot marshal struct to json")
	}
	return errors.Wrap(protojson.Unmarshal(bs, m), "cannot unmarshal message from json")
}

// BuildOperationRequest builds a RenderRequest for an Operation from the
// supplied inputs and function addresses.
func BuildOperationRequest(in OperationInputs) (*renderv1alpha1.RenderRequest, error) {
	opStruct, err := asStructFromTyped(in.Operation)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert Operation to protobuf")
	}

	fnInputs := make([]*renderv1alpha1.FunctionInput, 0, len(in.FunctionAddrs))
	for name, addr := range in.FunctionAddrs {
		fnInputs = append(fnInputs, &renderv1alpha1.FunctionInput{
			Name:    name,
			Address: addr,
		})
	}

	requiredStructs, err := unstructuredToStructs(in.RequiredResources)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert required resources to protobuf")
	}

	schemaStructs, err := schemasToStructs(in.RequiredSchemas)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert required schemas to protobuf")
	}

	credStructs, err := secretsToStructs(in.FunctionCredentials)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert credentials to protobuf")
	}

	return &renderv1alpha1.RenderRequest{
		Meta: &renderv1alpha1.RequestMeta{},
		Input: &renderv1alpha1.RenderRequest_Operation{
			Operation: &renderv1alpha1.OperationInput{
				Operation:         opStruct,
				Functions:         fnInputs,
				RequiredResources: requiredStructs,
				RequiredSchemas:   schemaStructs,
				Credentials:       credStructs,
			},
		},
	}, nil
}

// ParseOperationResponse converts an OperationOutput into unstructured types
// for the CLI.
func ParseOperationResponse(out *renderv1alpha1.OperationOutput) (OperationOutputs, error) {
	var op *opsv1alpha1.Operation
	if s := out.GetOperation(); s != nil {
		op = &opsv1alpha1.Operation{}
		if err := resource.AsObject(s, op); err != nil {
			return OperationOutputs{}, errors.Wrap(err, "cannot convert Operation from protobuf")
		}
	}

	applied := make([]kunstructured.Unstructured, 0, len(out.GetAppliedResources()))
	for _, s := range out.GetAppliedResources() {
		u := &kunstructured.Unstructured{}
		if err := resource.AsObject(s, u); err != nil {
			return OperationOutputs{}, errors.Wrap(err, "cannot convert applied resource from protobuf")
		}
		applied = append(applied, *u)
	}

	results := make([]kunstructured.Unstructured, 0, len(out.GetEvents()))
	for _, ev := range out.GetEvents() {
		results = append(results, kunstructured.Unstructured{Object: map[string]any{
			"apiVersion": "render.crossplane.io/v1beta1",
			"kind":       "Result",
			"severity":   ev.GetType(),
			"reason":     ev.GetReason(),
			"message":    ev.GetMessage(),
		}})
	}

	rrs := make([]*fnv1.ResourceSelector, len(out.GetRequiredResources()))
	for i, s := range out.GetRequiredResources() {
		rs := &fnv1.ResourceSelector{}
		if err := messageFromStruct(rs, s); err != nil {
			return OperationOutputs{}, errors.Wrap(err, "cannot convert resource selectors from structs")
		}
		rrs[i] = rs
	}

	rss := make([]*fnv1.SchemaSelector, len(out.GetRequiredSchemas()))
	for i, s := range out.GetRequiredSchemas() {
		ss := &fnv1.SchemaSelector{}
		if err := messageFromStruct(ss, s); err != nil {
			return OperationOutputs{}, errors.Wrap(err, "cannot convert schema selectors from structs")
		}
		rss[i] = ss
	}

	return OperationOutputs{
		Operation:         op,
		AppliedResources:  applied,
		Results:           results,
		RequiredResources: rrs,
		RequiredSchemas:   rss,
	}, nil
}

func asStructFromTyped(o runtime.Object) (*structpb.Struct, error) {
	data, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
	if err != nil {
		return nil, errors.Wrap(err, "cannot convert typed object to unstructured")
	}
	u := &kunstructured.Unstructured{Object: data}
	return resource.AsStruct(u)
}

// filterObservedXR drops any observed resource that is really the composite
// resource itself. A render run emits the XR as its first output document, so
// an --observed-resources file produced by a previous run usually contains a
// UID-less copy of the XR. Keyed by GVK+namespace+name, that copy would
// overwrite the real XR in the engine's store and blank its UID, causing the
// ownership check to drop every composed resource. The XR is already supplied
// as the positional argument, so the copy is redundant. See issue #47.
func filterObservedXR(observed []composed.Unstructured, xr *ucomposite.Unstructured) []composed.Unstructured {
	out := make([]composed.Unstructured, 0, len(observed))
	for i := range observed {
		o := observed[i]
		if o.GroupVersionKind() == xr.GroupVersionKind() &&
			o.GetNamespace() == xr.GetNamespace() &&
			o.GetName() == xr.GetName() {
			continue
		}
		out = append(out, o)
	}
	return out
}

func composedToStructs(resources []composed.Unstructured) ([]*structpb.Struct, error) {
	out := make([]*structpb.Struct, 0, len(resources))
	for i := range resources {
		s, err := resource.AsStruct(&resources[i])
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func unstructuredToStructs(resources []kunstructured.Unstructured) ([]*structpb.Struct, error) {
	out := make([]*structpb.Struct, 0, len(resources))
	for i := range resources {
		s, err := resource.AsStruct(&resources[i])
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func schemasToStructs(schemas []spec3.OpenAPI) ([]*structpb.Struct, error) {
	out := make([]*structpb.Struct, len(schemas))
	for i, schema := range schemas {
		bs, err := schema.MarshalJSON()
		if err != nil {
			return nil, err
		}

		out[i] = &structpb.Struct{}
		if err := out[i].UnmarshalJSON(bs); err != nil {
			return nil, err
		}
	}

	return out, nil
}

func secretsToStructs(secrets []corev1.Secret) ([]*structpb.Struct, error) {
	out := make([]*structpb.Struct, 0, len(secrets))
	for i := range secrets {
		s, err := asStructFromTyped(&secrets[i])
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}
