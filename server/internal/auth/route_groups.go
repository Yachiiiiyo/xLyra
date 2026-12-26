package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/catalog"
	"xlyra/server/internal/store"
)

func APIKeyRestricted(apiKey store.APIKey) bool {
	return apiKey.SitePolicy == "allow_list" || apiKey.ModelPolicy == "allow_list"
}

func RouteGroupUsable(group store.RouteGroup, restricted bool, selected bool) bool {
	return selected || (group.Access == store.RouteGroupAccessAll && !restricted)
}

func (s *Service) enabledRouteGroup(ctx context.Context, name string) (store.RouteGroup, bool, error) {
	repo := store.NewRouteGroupRepository(s.db)
	group, found, err := repo.FindByModelName(ctx, catalog.NormalizeModelKey(name))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return store.RouteGroup{}, false, nil
	}
	if err != nil || !found || !group.Enabled {
		return store.RouteGroup{}, false, err
	}
	hasMembers, err := repo.HasMembers(ctx, group.ID)
	if err != nil || !hasMembers {
		return store.RouteGroup{}, false, err
	}
	return group, true, nil
}

func (s *Service) routeGroupSelected(ctx context.Context, group store.RouteGroup, apiKeyID uuid.UUID, restricted bool) (bool, error) {
	if group.Access == store.RouteGroupAccessAll && !restricted {
		return false, nil
	}
	return store.NewRouteGroupRepository(s.db).Selected(ctx, apiKeyID, group.ID)
}

func (s *Service) routeGroupAccess(ctx context.Context, apiKey store.APIKey, modelKey string) (APIKeyRouteAccess, bool, error) {
	group, found, err := s.enabledRouteGroup(ctx, modelKey)
	if err != nil || !found {
		return APIKeyRouteAccess{}, false, err
	}
	restricted := APIKeyRestricted(apiKey)
	selected, err := s.routeGroupSelected(ctx, group, apiKey.ID, restricted)
	if err != nil {
		return APIKeyRouteAccess{}, true, err
	}
	if RouteGroupUsable(group, restricted, selected) {
		return APIKeyRouteAccess{
			Allowed:        true,
			APIKey:         apiKey,
			RequestedModel: modelKey,
			ModelKey:       group.ModelName,
			RouteGroup:     &group,
		}, true, nil
	}
	exists, err := s.canonicalModelNameExists(ctx, group.ModelName)
	if err != nil {
		return APIKeyRouteAccess{}, true, err
	}
	if !exists {
		return APIKeyRouteAccess{APIKey: apiKey, RequestedModel: modelKey, ModelKey: group.ModelName}, true, ErrModelNotAllowed
	}
	return APIKeyRouteAccess{}, false, nil
}

func (s *Service) canonicalModelNameExists(ctx context.Context, name string) (bool, error) {
	_, err := s.canonicalModels.GetByKey(ctx, name)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	_, _, err = s.canonicalModels.GetAliasWithModel(ctx, name)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	return false, nil
}

func (s *Service) APIKeyRouteGroupIDs(ctx context.Context, apiKeyID uuid.UUID) ([]uuid.UUID, error) {
	return store.NewRouteGroupRepository(s.db).GroupIDsForAPIKey(ctx, apiKeyID)
}

func (s *Service) AllAPIKeyRouteGroupIDs(ctx context.Context) (map[uuid.UUID][]uuid.UUID, error) {
	permissions, err := store.NewRouteGroupRepository(s.db).Permissions(ctx)
	if err != nil {
		return nil, err
	}
	result := map[uuid.UUID][]uuid.UUID{}
	for _, permission := range permissions {
		result[permission.APIKeyID] = append(result[permission.APIKeyID], permission.RouteGroupID)
	}
	return result, nil
}

func (s *Service) checkRouteGroupIDs(ctx context.Context, ids []uuid.UUID) error {
	repo := store.NewRouteGroupRepository(s.db)
	for _, id := range ids {
		if _, err := repo.GetByID(ctx, id); err != nil {
			return fmt.Errorf("route group %s was not found", id)
		}
	}
	return nil
}

type modelRuleGroupAccess struct {
	restricted bool
	selected   []uuid.UUID
}

func (s *Service) modelRuleGroupAccess(ctx context.Context, apiKeyID uuid.UUID, modelPolicy string, sitePolicy string, routeGroupIDs []uuid.UUID) modelRuleGroupAccess {
	access := modelRuleGroupAccess{
		restricted: APIKeyRestricted(store.APIKey{ModelPolicy: modelPolicy, SitePolicy: sitePolicy}),
		selected:   routeGroupIDs,
	}
	if routeGroupIDs == nil && apiKeyID != uuid.Nil {
		if ids, err := s.APIKeyRouteGroupIDs(ctx, apiKeyID); err == nil {
			access.selected = ids
		}
	}
	return access
}
