package catalog

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/store"
)

func TestCreateMarksManualCreatedWhenReplacingAutoCreatedModel(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	modelID := uuid.New()
	db := catalogPostgresGorm(t)
	queryStep := 0
	var createdModel store.CanonicalModel
	var savedModel store.CanonicalModel

	replaceCatalogQueryCallback(t, db, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.CanonicalModel:
			queryStep++
			if queryStep == 1 {
				*dest = nil
			} else {
				*dest = []store.CanonicalModel{{
					ID:           modelID,
					ModelKey:     "gpt-5",
					DisplayName:  "Draft Name",
					Provider:     "openai",
					Category:     "chat",
					Capabilities: store.JSON(`{"auto_created":true,"raw_name":"legacy"}`),
					Status:       "archived",
				}}
			}
			tx.Statement.RowsAffected = int64(len(*dest))
		case *store.CanonicalModel:
			*dest = store.CanonicalModel{
				ID:           modelID,
				ModelKey:     "gpt-5",
				DisplayName:  "Draft Name",
				Provider:     "openai",
				Category:     "chat",
				Capabilities: store.JSON(`{"auto_created":true,"raw_name":"legacy"}`),
				Status:       "archived",
			}
			tx.Statement.RowsAffected = 1
		default:
			tx.AddError(errors.New("unexpected catalog query destination"))
		}
	})
	replaceCatalogCreateCallback(t, db, func(tx *gorm.DB) {
		model, ok := tx.Statement.Dest.(*store.CanonicalModel)
		if !ok {
			tx.AddError(errors.New("unexpected catalog create destination"))
			return
		}
		model.ID = modelID
		createdModel = *model
		tx.Statement.RowsAffected = 1
	})
	replaceCatalogUpdateCallback(t, db, func(tx *gorm.DB) {
		model, ok := tx.Statement.Dest.(*store.CanonicalModel)
		if !ok {
			tx.AddError(errors.New("unexpected catalog update destination"))
			return
		}
		savedModel = *model
		tx.Statement.RowsAffected = 1
	})

	service := &Service{db: catalogStoreWithGorm(t, db)}
	model, err := service.Create(ctx, UpsertCanonicalModelInput{
		ModelKey:    " OpenAI/GPT-5 ",
		DisplayName: " GPT 5 Manual ",
		Provider:    " OpenAI ",
		Capabilities: map[string]any{
			"vision": true,
		},
		Status: "active",
	})
	if err != nil {
		t.Fatalf("Create returned error: %v", err)
	}

	if createdModel.ID != modelID || createdModel.ModelKey != "gpt-5" ||
		createdModel.DisplayName != "GPT 5 Manual" || createdModel.Provider != "OpenAI" ||
		createdModel.Category != "chat" || createdModel.Status != "active" {
		t.Fatalf("createdModel = %#v, want normalized manual model", createdModel)
	}
	if string(createdModel.Capabilities) != `{"vision":true}` {
		t.Fatalf("created capabilities = %s, want encoded input capabilities", createdModel.Capabilities)
	}
	if model.ID != modelID || savedModel.ID != modelID || savedModel.DisplayName != "GPT 5 Manual" ||
		savedModel.Status != "active" {
		t.Fatalf("model=%#v savedModel=%#v, want manually marked active model", model, savedModel)
	}
	if string(savedModel.Capabilities) != `{"auto_created":false,"manual_created":true,"source":"manual_create"}` {
		t.Fatalf("saved capabilities = %s, want manual-create marker without raw_name", savedModel.Capabilities)
	}
}

func TestCreatePreservesCustomPrefixAndRejectsDuplicateActiveModel(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	baseID := uuid.New()
	archivedID := uuid.New()
	db := catalogPostgresGorm(t)
	state := &fakeCatalogState{
		models: []store.CanonicalModel{
			{
				ID:          baseID,
				ModelKey:    "deepseek-v4.1-flash",
				DisplayName: "DeepSeek V4.1 Flash",
				Provider:    "deepseek",
				Category:    "chat",
				Status:      "active",
			},
			{
				ID:          archivedID,
				ModelKey:    "archived-deepseek-v4.1-flash",
				DisplayName: "Old Archived",
				Provider:    "deepseek",
				Category:    "chat",
				Status:      "archived",
			},
		},
	}
	state.install(t, db)
	st := catalogStoreWithGorm(t, db)
	service := &Service{db: st, capabilities: NewCapabilityService(st)}

	created, err := service.Create(ctx, UpsertCanonicalModelInput{
		ModelKey:    "cyber/deepseek-v4.1-flash",
		DisplayName: "CYBER DEEPSEEK V4.1 FLASH",
	})
	if err != nil {
		t.Fatalf("Create prefixed model returned error: %v", err)
	}
	if created.ID == baseID || created.ModelKey != "cyber-deepseek-v4.1-flash" || created.DisplayName != "CYBER DEEPSEEK V4.1 FLASH" || created.Provider != "deepseek" {
		t.Fatalf("created = %#v, want independent cyber-deepseek-v4.1-flash", created)
	}
	if state.models[0].DisplayName != "DeepSeek V4.1 Flash" || state.models[0].ModelKey != "deepseek-v4.1-flash" {
		t.Fatalf("existing base model was mutated: %#v", state.models[0])
	}

	createdWithoutDisplayName, err := service.Create(ctx, UpsertCanonicalModelInput{
		ModelKey: "edge/deepseek-v4.1-flash",
	})
	if err != nil {
		t.Fatalf("Create prefixed model without display name returned error: %v", err)
	}
	if createdWithoutDisplayName.ModelKey != "edge-deepseek-v4.1-flash" || createdWithoutDisplayName.DisplayName != "edge-deepseek-v4.1-flash" {
		t.Fatalf("createdWithoutDisplayName = %#v, want display_name to stay edge-deepseek-v4.1-flash", createdWithoutDisplayName)
	}

	_, err = service.Create(ctx, UpsertCanonicalModelInput{
		ModelKey:    "deepseek/deepseek-v4.1-flash",
		DisplayName: "SHOULD NOT OVERWRITE",
	})
	if !errors.Is(err, ErrCanonicalModelAlreadyExists) {
		t.Fatalf("duplicate Create error = %v, want ErrCanonicalModelAlreadyExists", err)
	}
	if state.models[0].DisplayName != "DeepSeek V4.1 Flash" {
		t.Fatalf("duplicate Create overwrote existing model: %#v", state.models[0])
	}

	restored, err := service.Create(ctx, UpsertCanonicalModelInput{
		ModelKey:    "archived/deepseek-v4.1-flash",
		DisplayName: "RESTORED ARCHIVED",
	})
	if err != nil {
		t.Fatalf("Create archived model returned error: %v", err)
	}
	if restored.ID != archivedID || restored.Status != "active" || restored.DisplayName != "RESTORED ARCHIVED" {
		t.Fatalf("restored = %#v, want restored archived model", restored)
	}
}

func TestUpdateRejectsConflictingModelKeyAndAllowsSameRecord(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	baseID := uuid.New()
	customID := uuid.New()
	db := catalogPostgresGorm(t)
	state := &fakeCatalogState{
		models: []store.CanonicalModel{
			{ID: baseID, ModelKey: "deepseek-v4.1-flash", DisplayName: "DeepSeek V4.1 Flash", Provider: "deepseek", Category: "chat", Status: "active"},
			{ID: customID, ModelKey: "cyber-deepseek-v4.1-flash", DisplayName: "CYBER DeepSeek V4.1 Flash", Provider: "deepseek", Category: "chat", Status: "active"},
		},
	}
	state.install(t, db)
	service := &Service{db: catalogStoreWithGorm(t, db)}

	_, err := service.Update(ctx, customID, UpsertCanonicalModelInput{
		ModelKey:    "deepseek/deepseek-v4.1-flash",
		DisplayName: "Conflict",
	})
	if !errors.Is(err, ErrCanonicalModelAlreadyExists) {
		t.Fatalf("conflicting Update error = %v, want ErrCanonicalModelAlreadyExists", err)
	}

	updated, err := service.Update(ctx, customID, UpsertCanonicalModelInput{
		ModelKey:    "cyber/deepseek-v4.1-flash",
		DisplayName: "CYBER DeepSeek Updated",
	})
	if err != nil {
		t.Fatalf("Update same record returned error: %v", err)
	}
	if updated.ID != customID || updated.ModelKey != "cyber-deepseek-v4.1-flash" || updated.DisplayName != "CYBER DeepSeek Updated" {
		t.Fatalf("updated = %#v, want updated custom model", updated)
	}
}
