package storage

import (
	"context"
	"testing"
)

func TestRegistryRejectsDuplicateTypes(t *testing.T) {
	_, err := NewRegistry([]ProviderDefinition{
		{Info: ProviderInfo{ProviderType: "fixture"}},
		{Info: ProviderInfo{ProviderType: "fixture"}},
	})
	if err == nil {
		t.Fatal("registered the same provider twice")
	}
}

func TestRegistryValidatesProviderCapabilities(t *testing.T) {
	dummyAuth := func(Record, AuthPersistFunc, AuthGuardFunc) (AuthService, error) {
		return nil, context.Canceled
	}
	invalid := []ProviderDefinition{
		{Info: ProviderInfo{ProviderType: "missing_auth", BrowserAuth: true}},
		{Info: ProviderInfo{ProviderType: "unexpected_auth", BrowserAuth: false}, AuthFactory: dummyAuth},
		{Info: ProviderInfo{ProviderType: "secret_without_auth", BrowserAuth: false}, AcceptsClientSecret: true},
	}
	for _, def := range invalid {
		if _, err := NewRegistry([]ProviderDefinition{def}); err == nil {
			t.Errorf("expected Register to reject invalid definition %q", def.Info.ProviderType)
		}
	}
}
