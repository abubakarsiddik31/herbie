package storage

import (
	"encoding/json"
	"testing"
)

func TestJSONEqualIgnoresKeyOrderAndWhitespace(t *testing.T) {
	a := json.RawMessage(`[{"id":"n1","data":{"a":1,"b":[1,2]}}]`)
	b := json.RawMessage(`[ { "data": {"b":[1,2], "a":1}, "id":"n1" } ]`)
	if !graphJSONEqual(a, b) {
		t.Fatal("semantically equal graphs reported different (would mint spurious versions)")
	}
	if graphJSONEqual(a, json.RawMessage(`[{"id":"n1","data":{"a":2,"b":[1,2]}}]`)) {
		t.Fatal("different graphs reported equal (edits would not be versioned)")
	}
	if !graphJSONEqual(nil, json.RawMessage("null")) {
		t.Fatal("empty and null should compare equal")
	}
}

func TestWorkflowsVersionCapDefault(t *testing.T) {
	if got := (&Workflows{}).versionCap(); got != 100 {
		t.Fatalf("default cap = %d", got)
	}
	if got := (&Workflows{}).WithMaxVersions(7).versionCap(); got != 7 {
		t.Fatalf("cap = %d", got)
	}
}
