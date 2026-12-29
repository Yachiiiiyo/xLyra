package catalog

import (
	"reflect"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"xlyra/server/internal/modelcapabilities"
	"xlyra/server/internal/store"
)

func TestCatalogEmptyProtocolsPreserveCodexImageCapability(t *testing.T) {
	for _, test := range []struct {
		endpoints string
		want      []string
	}{
		{"null", []string{"openai-image"}},
		{"[]", []string{"openai-image"}},
		{`["openai-image"]`, []string{"openai-image"}},
		{`["openai-response"]`, []string{"openai-response"}},
	} {
		t.Run(test.endpoints, func(t *testing.T) {
			service := catalogServiceWithQueryCallback(t, func(tx *gorm.DB) {
				models := tx.Statement.Dest.(*[]store.CanonicalModel)
				*models = []store.CanonicalModel{{ModelKey: "gpt-image-2", PricingSource: store.CanonicalPricingSourceCatalog, Capabilities: store.JSON(`{}`), SupportedEndpointTypes: store.JSON(test.endpoints)}}
				tx.RowsAffected = 1
			})
			result := NewCapabilityService(service.db).Enrich(t.Context(), modelcapabilities.Input{
				Provider: "openai", SiteType: "codex", ModelID: "gpt-image-2",
				BaseCapabilities: map[string]any{"source": "codex_image_route", "supported_endpoint_types": []string{"openai-image"}},
			})
			if !reflect.DeepEqual(result.Capabilities["supported_endpoint_types"], test.want) {
				t.Fatalf("enriched protocols = %#v", result.Capabilities["supported_endpoint_types"])
			}
		})
	}
}

func TestCatalogCapabilitiesRemainAvailableForManualPricing(t *testing.T) {
	service := catalogServiceWithQueryCallback(t, func(tx *gorm.DB) {
		models := tx.Statement.Dest.(*[]store.CanonicalModel)
		*models = []store.CanonicalModel{
			{
				ModelKey:               "deepseek-v4.1-flash",
				PricingSource:          store.CanonicalPricingSourceManual,
				Capabilities:           store.JSON(`{"reasoning":true}`),
				SupportedEndpointTypes: store.JSON(`["openai","openai-response","anthropic-messages"]`),
			},
		}
		tx.RowsAffected = 1
	})

	result := NewCapabilityService(service.db).Enrich(t.Context(), modelcapabilities.Input{
		Provider: "openai",
		SiteType: "openai",
		ModelID:  "deepseek-v4.1-flash",
		BaseCapabilities: map[string]any{
			"source":                   "upstream",
			"supported_endpoint_types": []string{"openai"},
		},
	})

	if got := result.Capabilities["supported_endpoint_types"]; !reflect.DeepEqual(got, []string{"anthropic-messages", "openai", "openai-response"}) {
		t.Fatalf("manual-priced catalog endpoints = %#v", got)
	}
}

func TestCatalogCapabilitiesPreferActivePrefixedCanonicalModel(t *testing.T) {
	service := catalogServiceWithQueryCallback(t, func(tx *gorm.DB) {
		models := tx.Statement.Dest.(*[]store.CanonicalModel)
		*models = []store.CanonicalModel{
			{
				ModelKey:               "deepseek-v4.1-flash",
				DisplayName:            "DeepSeek V4.1 Flash",
				Status:                 "active",
				Capabilities:           store.JSON(`{"reasoning":true}`),
				SupportedEndpointTypes: store.JSON(`["openai"]`),
			},
			{
				ModelKey:               "cyber-deepseek-v4.1-flash",
				DisplayName:            "CYBER DeepSeek V4.1 Flash",
				Status:                 "active",
				Capabilities:           store.JSON(`{"reasoning":true}`),
				SupportedEndpointTypes: store.JSON(`["openai","openai-response"]`),
			},
			{
				ModelKey:               "deepseek-v4.1-flash-1017",
				DisplayName:            "Archived Snapshot",
				Status:                 "archived",
				Capabilities:           store.JSON(`{}`),
				SupportedEndpointTypes: store.JSON(`[]`),
			},
		}
		tx.RowsAffected = int64(len(*models))
	})

	caps := NewCapabilityService(service.db)
	prefixed := caps.Enrich(t.Context(), modelcapabilities.Input{
		Provider: "openai",
		SiteType: "openai",
		ModelID:  "cyber/deepseek-v4.1-flash",
	})
	if prefixed.Capabilities["name"] != "CYBER DeepSeek V4.1 Flash" {
		t.Fatalf("prefixed capability name = %#v, want CYBER DeepSeek V4.1 Flash", prefixed.Capabilities["name"])
	}

	snapshot := caps.Enrich(t.Context(), modelcapabilities.Input{
		Provider: "openai",
		SiteType: "openai",
		ModelID:  "deepseek-v4.1-flash-1017",
	})
	if snapshot.Capabilities["name"] != "DeepSeek V4.1 Flash" {
		t.Fatalf("archived snapshot fallback name = %#v, want DeepSeek V4.1 Flash", snapshot.Capabilities["name"])
	}
}

func TestCatalogCapabilitiesHonorCanonicalModelIDAndHyphenVersion(t *testing.T) {
	t.Parallel()

	activeID := uuid.New()
	archivedID := uuid.New()
	models := []store.CanonicalModel{
		{
			ID:                     activeID,
			ModelKey:               "deepseek-v4.1-flash",
			DisplayName:            "DeepSeek V4.1 Flash",
			Status:                 "active",
			Capabilities:           store.JSON(`{"reasoning":true}`),
			SupportedEndpointTypes: store.JSON(`["openai","openai-response","anthropic-messages"]`),
		},
		{
			ID:                     archivedID,
			ModelKey:               "deepseek-v4-1-flash",
			DisplayName:            "Archived Variant",
			Status:                 "archived",
			Capabilities:           store.JSON(`{}`),
			SupportedEndpointTypes: store.JSON(`[]`),
		},
	}

	service := catalogServiceWithQueryCallback(t, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *store.CanonicalModel:
			id, _ := extractUUIDClause(tx, "id")
			for _, m := range models {
				if m.ID == id {
					*dest = m
					tx.RowsAffected = 1
					return
				}
			}
			tx.AddError(gorm.ErrRecordNotFound)
		case *[]store.CanonicalModel:
			*dest = append([]store.CanonicalModel(nil), models...)
			tx.RowsAffected = int64(len(*dest))
		}
	})

	caps := NewCapabilityService(service.db)

	bound := caps.Enrich(t.Context(), modelcapabilities.Input{
		Provider:         "openai",
		SiteType:         "openai",
		ModelID:          "custom-vip-alias",
		CanonicalModelID: activeID.String(),
		BaseCapabilities: map[string]any{
			"source":                   "upstream",
			"supported_endpoint_types": []string{"openai", "anthropic-messages"},
		},
	})
	if got := bound.Capabilities["supported_endpoint_types"]; !reflect.DeepEqual(got, []string{"anthropic-messages", "openai", "openai-response"}) {
		t.Fatalf("manual bound endpoints = %#v, want catalog endpoints", got)
	}
	if bound.Capabilities["name"] != "DeepSeek V4.1 Flash" {
		t.Fatalf("manual bound name = %#v, want DeepSeek V4.1 Flash", bound.Capabilities["name"])
	}

	hyphen := caps.Enrich(t.Context(), modelcapabilities.Input{
		Provider:         "openai",
		SiteType:         "openai",
		ModelID:          "deepseek-v4-1-flash",
		CanonicalModelID: archivedID.String(),
		BaseCapabilities: map[string]any{
			"source":                   "upstream",
			"supported_endpoint_types": []string{"openai", "anthropic-messages"},
		},
	})
	if got := hyphen.Capabilities["supported_endpoint_types"]; !reflect.DeepEqual(got, []string{"anthropic-messages", "openai", "openai-response"}) {
		t.Fatalf("hyphen version endpoints = %#v, want deepseek-v4.1-flash catalog endpoints", got)
	}
	if hyphen.Capabilities["name"] != "DeepSeek V4.1 Flash" {
		t.Fatalf("hyphen version name = %#v, want DeepSeek V4.1 Flash", hyphen.Capabilities["name"])
	}
}
