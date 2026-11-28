package storage

import "testing"

func TestRegistryRejectsDuplicateTypes(t *testing.T) {
	_, err := NewRegistry([]ProviderDefinition{
		{Info: ProviderInfo{ProviderType: "fixture"}},
		{Info: ProviderInfo{ProviderType: "fixture"}},
	})
	if err == nil {
		t.Fatal("registered the same provider twice")
	}
}
