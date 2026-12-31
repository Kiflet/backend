package api

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// Surface leaves in spec only the operations with one of tags, and the
// paths that still have one. scripts/api-breaking.sh compares the public
// and driver operations, which may not break, on their own.
func Surface(spec *openapi3.T, tags []string) {
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if !slices.ContainsFunc(op.Tags, func(t string) bool { return slices.Contains(tags, t) }) {
				item.SetOperation(method, nil)
			}
		}
		if len(item.Operations()) == 0 {
			spec.Paths.Delete(path)
		}
	}
}

// Document is the published description of the operations tagged tag:
// for public, the public API's openapi.json (docs/architecture.md,
// section 11, "Who may call what": the published documentation shows only
// those). It has the operations with that tag, the webhooks, and only the
// components they use; its description is the tag's. make api writes it
// from api/openapi/v1.yaml.
func Document(spec *openapi3.T, tag string) ([]byte, error) {
	Surface(spec, []string{tag})
	t := spec.Tags.Get(tag)
	if t == nil {
		return nil, errors.New("no tag " + tag)
	}
	spec.Info.Description = t.Description
	spec.Tags = nil
	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			op.Tags = nil
			// It is for a caller with a key, as the whole file says.
			op.Security = keyOnly(op.Security)
		}
	}
	if err := prune(spec); err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// keyOnly leaves out the dashboard's session where an operation takes it
// beside another credential: with one left, the file's own default says it.
func keyOnly(sec *openapi3.SecurityRequirements) *openapi3.SecurityRequirements {
	if sec == nil || len(*sec) < 2 {
		return sec
	}
	kept := slices.DeleteFunc(slices.Clone(*sec), func(r openapi3.SecurityRequirement) bool {
		_, session := r["sessionCookie"]
		return session
	})
	if len(kept) == 1 {
		return nil
	}
	return &kept
}

// prune leaves out the components that nothing left in spec uses, directly
// or through another component.
func prune(spec *openapi3.T) error {
	c := spec.Components
	if c == nil {
		return nil
	}
	used, err := referenced(spec)
	if err != nil {
		return err
	}
	// Security schemes are named by requirements, not referenced.
	for _, requirement := range requirements(spec) {
		for name := range requirement {
			used["securitySchemes/"+name] = true
		}
	}
	keepUsed(used, "schemas", c.Schemas)
	keepUsed(used, "parameters", c.Parameters)
	keepUsed(used, "headers", c.Headers)
	keepUsed(used, "requestBodies", c.RequestBodies)
	keepUsed(used, "responses", c.Responses)
	keepUsed(used, "securitySchemes", c.SecuritySchemes)
	keepUsed(used, "examples", c.Examples)
	keepUsed(used, "links", c.Links)
	keepUsed(used, "callbacks", c.Callbacks)
	return nil
}

// keepUsed leaves in components of a kind only those that are used.
func keepUsed[M ~map[string]V, V any](used map[string]bool, kind string, components M) {
	maps.DeleteFunc(components, func(name string, _ V) bool { return !used[kind+"/"+name] })
}

// requirements are what callers must show, for the whole of spec and for each operation.
func requirements(spec *openapi3.T) []openapi3.SecurityRequirement {
	all := slices.Clone(spec.Security)
	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			if op.Security != nil {
				all = append(all, *op.Security...)
			}
		}
	}
	return all
}

// referenced are the components that spec's paths and webhooks refer to, and those that these
// refer to in turn, as "schemas/Shipment".
func referenced(spec *openapi3.T) (map[string]bool, error) {
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	refs := references{used: map[string]bool{}}
	refs.components, _ = doc["components"].(map[string]any)
	delete(doc, "components")
	refs.follow(doc)
	return refs.used, nil
}

// references follows the $refs of a specification.
type references struct {
	components map[string]any
	used       map[string]bool
}

func (r references) follow(v any) {
	switch v := v.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			r.use(ref)
		}
		for _, inside := range v {
			r.follow(inside)
		}
	case []any:
		for _, inside := range v {
			r.follow(inside)
		}
	}
}

// use notes the component that ref names, and follows what that one refers to.
func (r references) use(ref string) {
	name, ok := strings.CutPrefix(ref, "#/components/")
	if !ok || r.used[name] {
		return
	}
	r.used[name] = true
	kind, key, _ := strings.Cut(name, "/")
	if group, ok := r.components[kind].(map[string]any); ok {
		r.follow(group[key])
	}
}
