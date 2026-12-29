package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"xlyra/server/internal/modelcapabilities"
	"xlyra/server/internal/store"
)

type capabilitySource struct{ db *store.Store }

func NewCapabilityService(db *store.Store) *modelcapabilities.Service {
	return modelcapabilities.NewWithConfig(modelcapabilities.Config{Catalog: capabilitySource{db: db}})
}

func (capabilitySource) Name() string { return "catalog" }

func (s capabilitySource) Lookup(ctx context.Context, input modelcapabilities.Input) (map[string]any, bool, error) {
	if s.db == nil || s.db.DB() == nil {
		return nil, false, nil
	}
	rawNormalized := NormalizeModelKey(input.ModelID)
	key := CanonicalModelKeyFromUpstream(input.ModelID)
	boundID, boundErr := uuid.Parse(strings.TrimSpace(input.CanonicalModelID))
	hasBoundID := boundErr == nil && boundID != uuid.Nil
	if !hasBoundID && rawNormalized == "" && key == "" {
		return nil, false, nil
	}
	repo := store.NewCanonicalModelRepository(s.db.DB())
	var (
		model store.CanonicalModel
		err   = gorm.ErrRecordNotFound
	)
	if hasBoundID {
		boundModel, getErr := repo.GetByID(ctx, boundID)
		if getErr == nil {
			if boundModel.Status != "archived" {
				model = boundModel
				err = nil
			}
		} else if !errors.Is(getErr, gorm.ErrRecordNotFound) {
			return nil, false, getErr
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) && rawNormalized != "" && rawNormalized != key {
		rawModel, rawErr := repo.GetByKey(ctx, rawNormalized)
		if rawErr == nil {
			if rawModel.Status != "archived" {
				model = rawModel
				err = nil
			}
		} else if !errors.Is(rawErr, gorm.ErrRecordNotFound) {
			return nil, false, rawErr
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) && (rawNormalized != "" || key != "") {
		model, err = repo.GetByKey(ctx, key)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && model.Status == "archived") {
			if _, aliasModel, found, aliasErr := lookupCanonicalAlias(ctx, repo, rawNormalized, key); aliasErr != nil {
				return nil, false, aliasErr
			} else if found && aliasModel.Status != "archived" {
				model = aliasModel
				err = nil
			}
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	values := map[string]any{}
	if err := json.Unmarshal(model.Capabilities, &values); err != nil {
		return nil, false, err
	}
	if values == nil {
		values = map[string]any{}
	}
	var endpoints []string
	if err := json.Unmarshal(model.SupportedEndpointTypes, &endpoints); err != nil {
		return nil, false, err
	}
	delete(values, "supported_endpoint_types")
	if len(endpoints) > 0 {
		values["supported_endpoint_types"] = endpoints
	}
	values["name"] = model.DisplayName
	values["category"] = model.Category
	if model.ContextWindow.Valid {
		values["context_window"] = model.ContextWindow.Int32
	}
	if model.MaxOutputTokens.Valid {
		values["max_output_tokens"] = model.MaxOutputTokens.Int32
	}
	return values, true, nil
}
