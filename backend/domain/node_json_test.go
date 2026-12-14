package domain

import (
	"encoding/json"
	"testing"
)

func TestNodeUnmarshalDefaultsAndZeroID(t *testing.T) {
	var omitted Node
	if err := json.Unmarshal([]byte(`{"label":"users","name":"email"}`), &omitted); err != nil {
		t.Fatalf("unmarshal omitted id failed: %v", err)
	}
	if omitted.Id != -1 {
		t.Fatalf("expected default Id=-1 when omitted, got %d", omitted.Id)
	}
	if omitted.Properties == nil || omitted.Properties["name"] != "email" {
		t.Fatalf("expected Properties[name]=email, got %+v", omitted.Properties)
	}

	var zeroID Node
	if err := json.Unmarshal([]byte(`{"id":0,"label":"users","unique":true,"degree":2,"properties":{"name":"id"}}`), &zeroID); err != nil {
		t.Fatalf("unmarshal zero id failed: %v", err)
	}
	if zeroID.Id != 0 {
		t.Fatalf("expected explicit Id=0 preserved, got %d", zeroID.Id)
	}
	if zeroID.Name != "id" || zeroID.Degree != 2 || !zeroID.IsUnique {
		t.Fatalf("unexpected normalized node: %+v", zeroID)
	}
	if zeroID.Properties["degree"] != "2" {
		t.Fatalf("expected Properties[degree]=2, got %q", zeroID.Properties["degree"])
	}
}

func TestRelationUnmarshalDefaultsAndZeroID(t *testing.T) {
	var omitted Relation
	if err := json.Unmarshal([]byte(`{"type":"FK","from_node":{"id":1},"to_node":{"id":2}}`), &omitted); err != nil {
		t.Fatalf("unmarshal relation failed: %v", err)
	}
	if omitted.Id != -1 {
		t.Fatalf("expected relation Id=-1 when omitted, got %d", omitted.Id)
	}
	if omitted.Properties == nil {
		t.Fatalf("expected non-nil Properties")
	}

	var zeroRel Relation
	if err := json.Unmarshal([]byte(`{"id":0,"type":"FK"}`), &zeroRel); err != nil {
		t.Fatalf("unmarshal relation id=0 failed: %v", err)
	}
	if zeroRel.Id != 0 {
		t.Fatalf("expected explicit relation Id=0 preserved, got %d", zeroRel.Id)
	}
}

func TestNodeNormalizeSynchronizesExplicitName(t *testing.T) {
	nd := &Node{
		Id:         1,
		Label:      "users",
		Name:       "new_email",
		Properties: map[string]string{"name": "old_email"},
	}
	nd.Normalize()
	if nd.Properties["name"] != "new_email" {
		t.Fatalf("expected Properties[name] updated to new_email, got %q", nd.Properties["name"])
	}
}
