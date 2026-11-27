package storage

import "testing"

func TestRegistryRejectsDuplicateTypes(t *testing.T) {
	_, err := NewRegistry([]ProviderInfo{{ProviderType: "fixture"}, {ProviderType: "fixture"}})
	if err == nil {
		t.Fatal("registered the same provider twice")
	}
}
