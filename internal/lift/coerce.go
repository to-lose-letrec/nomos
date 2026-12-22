package lift

import (
	"bytes"
	"encoding/json"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// unmarshalLiftedParagraph decodes a lift sample into p, first repairing the
// narrow class of type errors observed from weaker models (llama-3.1-8b):
// fields whose VALUE is correct but whose JSON TYPE is wrong — integers emitted
// as numeric strings, and arrays/objects emitted as JSON-string-encoded blobs.
//
// The repair is deliberately conservative. It only rewrites a value when the
// intended target type is unambiguous and the supplied value coerces cleanly to
// it; anything ambiguous or genuinely malformed is left untouched so the normal
// json.Unmarshal below still fails. We rescue sloppy encodings, we do not mask
// real errors and we never invent or drop data.
func unmarshalLiftedParagraph(raw []byte, p *dsl.Paragraph) error {
	if extracted, ok := extractJSONObject(raw); ok {
		raw = extracted
	}
	if coerced, ok := coerceLiftJSON(raw); ok {
		raw = coerced
	}
	return json.Unmarshal(raw, p)
}

// reasoningCloseTags are the chain-of-thought close markers a REASONING model
// (qwen3 <think>, others <thinking>/<reasoning>) emits before its actual answer.
// The structured-output answer follows the LAST such tag, so extractJSONObject
// discards everything up to and including it.
var reasoningCloseTags = [][]byte{[]byte("</think>"), []byte("</thinking>"), []byte("</reasoning>")}

// extractJSONObject isolates the lift's JSON object from wrapper text that weaker
// or REASONING models emit around it: <think>...</think> chain-of-thought blocks,
// ```json markdown fences, and leading/trailing prose. It first drops everything
// up to the last reasoning close-tag (the answer follows the thinking), then
// returns the OUTERMOST balanced {...} object via a string-aware brace scan.
//
// It returns (object, true) when a balanced object is found, and (raw, false)
// otherwise so the caller falls through to the raw bytes and the real parse error
// surfaces. It only ever DISCARDS wrapper outside the object — it never edits
// bytes inside it — so it cannot corrupt or invent a lift. This is the harness
// hardening that lets reasoning-model output (which response_format does not
// reliably suppress) parse instead of dropping to llm_response_unparseable.
func extractJSONObject(raw []byte) ([]byte, bool) {
	s := raw
	lower := bytes.ToLower(s)
	for _, tag := range reasoningCloseTags {
		if i := bytes.LastIndex(lower, tag); i >= 0 {
			cut := i + len(tag)
			s = s[cut:]
			lower = lower[cut:]
		}
	}

	start := bytes.IndexByte(s, '{')
	if start < 0 {
		return raw, false
	}
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1], true
			}
		}
	}
	return raw, false
}

// coerceLiftJSON walks the parsed paragraph object and repairs wrong-type
// fields in place, returning the re-marshaled bytes. The bool is false (and the
// returned bytes meaningless) when raw is not a JSON object — in that case the
// caller should fall through to the original bytes so the real parse error
// surfaces. A true return only means "we produced repaired bytes"; it does not
// assert the result unmarshals cleanly.
func coerceLiftJSON(raw []byte) ([]byte, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, false
	}

	coerceIntField(obj, "start_line")
	coerceIntField(obj, "end_line")

	// agreement: a JSON-string-encoded object -> the object, then its
	// integer fields (agreed/samples) if they arrived as numeric strings.
	if obj2, ok := unwrapStringObject(obj["agreement"]); ok {
		obj["agreement"] = obj2
	}
	coerceObjectIntFields(obj, "agreement", "agreed", "samples")

	// constraints: a JSON-string-encoded array -> the array itself, then
	// repair each element's wrong-type fields.
	if arr, ok := unwrapStringArray(obj["constraints"]); ok {
		obj["constraints"] = arr
	}
	if arr, ok := coerceConstraints(obj["constraints"]); ok {
		obj["constraints"] = arr
	}

	out, err := json.Marshal(obj)
	if err != nil {
		return nil, false
	}
	return out, true
}

// coerceConstraints repairs each element of the (already array-unwrapped)
// constraints value and returns the re-marshaled array with true when anything
// changed. Returns (nil, false) when the value is not a JSON array of objects
// or no element needed repair.
func coerceConstraints(raw json.RawMessage) (json.RawMessage, bool) {
	var arr []json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &arr) != nil {
		return nil, false
	}
	changed := false
	for i, elem := range arr {
		if repaired, ok := coerceConstraint(elem); ok {
			arr[i] = repaired
			changed = true
		}
	}
	if !changed {
		return nil, false
	}
	out, err := json.Marshal(arr)
	if err != nil {
		return nil, false
	}
	return out, true
}

// coerceConstraint repairs one constraint object. Returns the repaired bytes
// and true when anything changed, else (nil, false).
func coerceConstraint(raw json.RawMessage) (json.RawMessage, bool) {
	var c map[string]json.RawMessage
	if json.Unmarshal(raw, &c) != nil {
		return nil, false
	}
	changed := false

	// when / timing / agreement-style objects: a JSON-string-encoded object.
	if obj, ok := unwrapStringObject(c["when"]); ok {
		c["when"] = obj
		changed = true
	}
	if obj, ok := unwrapStringObject(c["timing"]); ok {
		c["timing"] = obj
		changed = true
	}
	// nested timing integer fields.
	if coerceObjectIntFields(c, "timing", "min_sec", "max_sec") {
		changed = true
	}

	// excludes: a JSON-string-encoded array of strings.
	if arr, ok := unwrapStringArray(c["excludes"]); ok {
		c["excludes"] = arr
		changed = true
	}

	if !changed {
		return nil, false
	}
	out, err := json.Marshal(c)
	if err != nil {
		return nil, false
	}
	return out, true
}

// coerceIntField rewrites obj[key] from a numeric JSON string ("5") to the
// number (5) when that is unambiguous. Leaves non-string, empty, or
// non-integer-string values untouched.
func coerceIntField(obj map[string]json.RawMessage, key string) {
	if n, ok := numericStringToInt(obj[key]); ok {
		obj[key] = n
	}
}

// coerceObjectIntFields descends into the (object-typed) value at objKey and
// coerces each named integer field inside it. Returns true if it rewrote
// obj[objKey]. No-op when the value is absent or not a JSON object.
func coerceObjectIntFields(obj map[string]json.RawMessage, objKey string, fields ...string) bool {
	raw := obj[objKey]
	if len(raw) == 0 {
		return false
	}
	var inner map[string]json.RawMessage
	if json.Unmarshal(raw, &inner) != nil {
		return false
	}
	changed := false
	for _, f := range fields {
		if n, ok := numericStringToInt(inner[f]); ok {
			inner[f] = n
			changed = true
		}
	}
	if !changed {
		return false
	}
	if out, err := json.Marshal(inner); err == nil {
		obj[objKey] = out
		return true
	}
	return false
}

// numericStringToInt returns the integer-number encoding of raw when raw is a
// JSON string holding a base-10 integer (e.g. "5" -> 5). Returns (nil, false)
// for anything else: already-numeric values, non-integer strings, floats, or
// empty input. A round-trip through json guarantees the rewritten value parses
// identically to the integer the model meant.
func numericStringToInt(raw json.RawMessage) (json.RawMessage, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, false // not a JSON string; leave it
	}
	var n int64
	if json.Unmarshal([]byte(s), &n) != nil {
		return nil, false // string did not hold a bare integer
	}
	out, err := json.Marshal(n)
	if err != nil {
		return nil, false
	}
	return out, true
}

// unwrapStringArray returns the parsed array when raw is a JSON string whose
// contents are themselves a JSON array (e.g. "[\"a\",\"b\"]"). Returns
// (nil, false) when raw is already an array, is not a string, or whose string
// body is not a JSON array.
func unwrapStringArray(raw json.RawMessage) (json.RawMessage, bool) {
	body, ok := stringBody(raw)
	if !ok {
		return nil, false
	}
	var arr []json.RawMessage
	if json.Unmarshal(body, &arr) != nil {
		return nil, false
	}
	return body, true
}

// unwrapStringObject returns the parsed object when raw is a JSON string whose
// contents are themselves a JSON object. Returns (nil, false) otherwise.
func unwrapStringObject(raw json.RawMessage) (json.RawMessage, bool) {
	body, ok := stringBody(raw)
	if !ok {
		return nil, false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return nil, false
	}
	return body, true
}

// stringBody decodes raw as a JSON string and returns its contents as bytes,
// reporting false when raw is absent or not a JSON string. Used to detect the
// "stringified array/object" encoding: the field arrives quoted, and its quoted
// body is the real JSON value.
func stringBody(raw json.RawMessage) ([]byte, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, false
	}
	return []byte(s), true
}
