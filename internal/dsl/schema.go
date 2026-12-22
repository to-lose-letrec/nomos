package dsl

// JSONSchema returns the JSON Schema (Draft 2020-12) that LLM structured
// output is constrained to during lift. The schema is hand-written to mirror
// the Go struct definitions in dsl.go; if you change one, update the other.
//
// The schema is intentionally strict: additionalProperties is false on every
// object so the LLM cannot smuggle in unstructured commentary inside data
// fields. Free-form text belongs in Paragraph.lift_notes, which the schema
// declares as a separate string slot.
func JSONSchema() string {
	return jsonSchema
}

const jsonSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "nomos.Paragraph",
  "type": "object",
  "additionalProperties": false,
  "required": ["hash", "start_line", "end_line", "text", "constraints"],
  "properties": {
    "hash": {"type": "string"},
    "source_file": {"type": "string"},
    "start_line": {"type": "integer", "minimum": 1},
    "end_line": {"type": "integer", "minimum": 1},
    "text": {"type": "string"},
    "lift_notes": {"type": "string"},
    "agreement": {
      "type": "object",
      "additionalProperties": false,
      "required": ["ratio", "agreed", "samples"],
      "properties": {
        "ratio": {"type": "number"},
        "agreed": {"type": "integer"},
        "samples": {"type": "integer"}
      }
    },
    "constraints": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["id", "kind"],
        "properties": {
          "id": {"type": "string"},
          "kind": {"type": "string", "enum": ["obligation", "prohibition", "mutual_exclusion", "timing", "permission", "domain"]},
          "actor": {"type": "string"},
          "action": {"type": "string"},
          "only_if": {"type": "boolean"},
          "when": {
            "type": "object",
            "additionalProperties": false,
            "required": ["variable", "op", "value"],
            "properties": {
              "variable": {"type": "string"},
              "op": {"type": "string", "enum": ["==", "!=", "<", "<=", ">", ">="]},
              "value": {"type": "string"}
            }
          },
          "when_all": {
            "type": "array",
            "items": {
              "type": "object",
              "additionalProperties": false,
              "required": ["variable", "op", "value"],
              "properties": {
                "variable": {"type": "string"},
                "op": {"type": "string", "enum": ["==", "!=", "<", "<=", ">", ">="]},
                "value": {"type": "string"}
              }
            }
          },
          "timing": {
            "type": "object",
            "additionalProperties": false,
            "required": ["bound"],
            "properties": {
              "bound": {"type": "string", "enum": ["within", "after", "before", "between"]},
              "min_sec": {"type": "integer", "minimum": 0},
              "max_sec": {"type": "integer", "minimum": 0},
              "trigger": {"type": "string"}
            }
          },
          "excludes": {
            "type": "array",
            "items": {"type": "string"}
          },
          "bound": {
            "type": "object",
            "additionalProperties": false,
            "required": ["var", "op", "value"],
            "properties": {
              "var": {"type": "string"},
              "op": {"type": "string", "enum": ["==", "!=", "<", "<=", ">", ">="]},
              "value": {"type": "string"}
            }
          },
          "mandate": {
            "type": "object",
            "additionalProperties": false,
            "required": ["attribute", "value"],
            "properties": {
              "attribute": {"type": "string"},
              "value": {"type": "string"}
            }
          }
        }
      }
    }
  }
}`
