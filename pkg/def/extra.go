package def

import (
	"encoding/json"
	"fmt"
)

// Extra holds the frontmatter keys that no field takes, with their
// values as the reader parsed them, such as "metadata", "license", and
// "hooks". Each value is a scalar, a list, or a map, so a store can
// keep it as JSON.
type Extra map[string]any

// Read returns the value of key as a T. It converts the value as
// [encoding/json] does: a map goes into a struct or a map, and a list
// into a slice. If the key is missing, ok is false and v is the zero
// value. Read has three results, as [session.Value.Read] has.
//
// A caller reads the "metadata" key of the Agent Skills format as:
//
//	type Meta struct {
//		Owner string `json:"owner"`
//	}
//	meta, ok, err := a.Extra.Read[Meta]("metadata")
func (e Extra) Read[T any](key string) (v T, ok bool, err error) {
	raw, ok := e[key]
	if !ok {
		return v, false, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return v, true, fmt.Errorf("def: extra key %q: %w", key, err)
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return v, true, fmt.Errorf("def: extra key %q: %w", key, err)
	}
	return v, true, nil
}

// clone returns a deep copy of e. The values of a reader are scalars,
// lists, and maps, so a copy of each list and map gives a copy that
// shares nothing with e.
func (e Extra) clone() Extra {
	if e == nil {
		return nil
	}
	out := make(Extra, len(e))
	for k, v := range e {
		out[k] = cloneValue(v)
	}
	return out
}

// cloneValue returns a deep copy of v, a value of [Extra].
func cloneValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return map[string]any(Extra(v).clone())
	case Extra:
		return v.clone()
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneValue(item)
		}
		return out
	default:
		return v
	}
}
