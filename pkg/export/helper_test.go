package export

import "encoding/json"

// jsonMarshal is a tiny indirection so tests do not import encoding/json twice.
func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }
