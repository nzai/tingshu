package pipeline

import (
	"encoding/json"
)

func mustJSON(v any) []byte {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return []byte("null")
	}
	return append(b, '\n')
}
