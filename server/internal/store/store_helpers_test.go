package store

import (
	"database/sql"
	"testing"
)

func TestVectorAndMapHelpers(t *testing.T) {
	if got := formatOptionalVector(nil); got != nil {
		t.Fatalf("formatOptionalVector(nil) = %v, want nil", got)
	}
	lit := formatOptionalVector([]float32{0.5, -1.25, 2.0})
	if lit == nil || *lit != "[0.5,-1.25,2]" {
		t.Fatalf("formatOptionalVector = %v", lit)
	}
	parsed, err := parseOptionalVector(sql.NullString{String: *lit, Valid: true})
	if err != nil || len(parsed) != 3 || parsed[0] != 0.5 || parsed[1] != -1.25 || parsed[2] != 2.0 {
		t.Fatalf("parseOptionalVector = %v, err = %v", parsed, err)
	}
	emptyVec, err := parseOptionalVector(sql.NullString{Valid: false})
	if err != nil || emptyVec != nil {
		t.Fatalf("parseOptionalVector(null) = %v, err = %v", emptyVec, err)
	}

	rawMap, err := marshalStringMap(map[string]string{"X-Key": "val"})
	if err != nil {
		t.Fatal(err)
	}
	decodedMap, err := unmarshalStringMap(rawMap)
	if err != nil || decodedMap["X-Key"] != "val" {
		t.Fatalf("unmarshalStringMap = %v, err = %v", decodedMap, err)
	}
}
