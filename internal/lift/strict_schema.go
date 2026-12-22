package lift

// strictSchema returns a strict-mode-compatible deep copy of a parsed
// JSON-Schema object for use in OpenAI/Fireworks `response_format` with
// strict:true.
//
// Strict json_schema on the OpenAI-compatible surface requires that every
// object node list ALL of its properties in `required` (and keep
// additionalProperties:false). The nomos DSL schema (internal/dsl/schema.go)
// and canon vocab schema (internal/canon/canon.go) declare several OPTIONAL
// fields (e.g. source_file, lift_notes, agreement, actor, action, when,
// timing, excludes). To satisfy strict mode WITHOUT making those fields
// genuinely mandatory, we promote every property into `required` but widen
// the type of each originally-optional property to also accept "null". The
// model may then emit those fields as null (i.e. absent-as-null) while the
// endpoint still type-enforces every present value.
//
// The transformation is response_format-local: it does NOT mutate the input
// (the same parsed map is still handed verbatim to the forced tool-call
// Parameters) and does NOT touch dsl.JSONSchema() or canon.NormalizerSchema.
func strictSchema(base map[string]any) map[string]any {
	return strictNode(base, false).(map[string]any)
}

// strictNode deep-copies an arbitrary JSON-Schema value, applying the
// strict-mode object transformation to every object node it encounters.
// optional reports whether the schema value being copied describes an
// originally-optional property of its parent object, in which case its type
// is widened to allow null.
func strictNode(v any, optional bool) any {
	switch n := v.(type) {
	case map[string]any:
		return strictObject(n, optional)
	case []any:
		cp := make([]any, len(n))
		for i, e := range n {
			cp[i] = strictNode(e, false)
		}
		return cp
	default:
		// Scalars (strings, numbers, bools, nil) are immutable; return as-is.
		return v
	}
}

// strictObject deep-copies a JSON-Schema node (a map). When the node is itself
// a JSON-Schema object type (has "type":"object" and a "properties" map), it
// rewrites `required` to the full property-key set and recurses into each
// property, marking the originally-optional ones for null-widening. It also
// recurses through "items" so array element schemas are transformed. When
// optional is true, the node's own "type" is widened to allow null.
func strictObject(node map[string]any, optional bool) map[string]any {
	cp := make(map[string]any, len(node))

	props, hasProps := mapField(node, "properties")
	origRequired := stringSet(node["required"])

	for k, val := range node {
		switch k {
		case "properties":
			// Handled below so we can pass per-property optionality.
			continue
		case "required":
			// Rewritten below from the full property set; skip the copy.
			if hasProps {
				continue
			}
			cp[k] = strictNode(val, false)
		case "items":
			// Array element schema: recurse, but element schemas are never
			// themselves "optional" in the null-widening sense.
			cp[k] = strictNode(val, false)
		case "type":
			cp[k] = widenType(val, optional)
		default:
			cp[k] = strictNode(val, false)
		}
	}

	if hasProps {
		newProps := make(map[string]any, len(props))
		keys := make([]any, 0, len(props))
		for pk, pv := range props {
			_, wasRequired := origRequired[pk]
			newProps[pk] = strictNode(pv, !wasRequired)
			keys = append(keys, pk)
		}
		cp["properties"] = newProps
		cp["required"] = keys
		// If "type" was absent on an object-with-properties node but the
		// node is optional, there's nothing to widen; widenType handled the
		// present-"type" case above.
	}

	return cp
}

// widenType returns a copy of a schema "type" value, adding "null" when
// optional is true. A string type "string" becomes ["string","null"]; an
// existing array type has "null" appended (deduplicated). When optional is
// false the type is returned unchanged (deep-copied for arrays).
func widenType(typeVal any, optional bool) any {
	switch t := typeVal.(type) {
	case string:
		if !optional {
			return t
		}
		return []any{t, "null"}
	case []any:
		cp := make([]any, 0, len(t)+1)
		hasNull := false
		for _, e := range t {
			cp = append(cp, e)
			if s, ok := e.(string); ok && s == "null" {
				hasNull = true
			}
		}
		if optional && !hasNull {
			cp = append(cp, "null")
		}
		return cp
	default:
		return typeVal
	}
}

// mapField returns node[key] as a map[string]any and whether it was present
// and of that type.
func mapField(node map[string]any, key string) (map[string]any, bool) {
	m, ok := node[key].(map[string]any)
	return m, ok
}

// stringSet builds a set from a JSON array of strings (e.g. a `required`
// list). A nil or non-array value yields an empty set.
func stringSet(v any) map[string]struct{} {
	set := map[string]struct{}{}
	arr, ok := v.([]any)
	if !ok {
		return set
	}
	for _, e := range arr {
		if s, ok := e.(string); ok {
			set[s] = struct{}{}
		}
	}
	return set
}
