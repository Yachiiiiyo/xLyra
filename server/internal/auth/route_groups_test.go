package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/store"
)

func TestResolveAPIKeyRouteAccessForRouteGroups(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		access      string
		disabled    bool
		empty       bool
		modelPolicy string
		sitePolicy  string
		selected    bool
		sameName    bool
		wantGroup   bool
		wantErr     error
	}{
		{name: "all unrestricted", access: "all", wantGroup: true},
		{name: "all unrestricted selected", access: "all", selected: true, wantGroup: true},
		{name: "all model restricted", access: "all", modelPolicy: "allow_list", wantErr: ErrModelNotAllowed},
		{name: "all site restricted", access: "all", sitePolicy: "allow_list", wantErr: ErrModelNotAllowed},
		{name: "all restricted selected", access: "all", modelPolicy: "allow_list", sitePolicy: "allow_list", selected: true, wantGroup: true},
		{name: "selected unrestricted", access: "selected", wantErr: ErrModelNotAllowed},
		{name: "selected unrestricted selected", access: "selected", selected: true, wantGroup: true},
		{name: "selected restricted", access: "selected", modelPolicy: "allow_list", wantErr: ErrModelNotAllowed},
		{name: "selected restricted selected with empty allow list", access: "selected", modelPolicy: "allow_list", selected: true, wantGroup: true},
		{name: "same name falls back to model rules", access: "selected", modelPolicy: "allow_list", sameName: true, wantErr: ErrModelNotAllowed},
		{name: "same name falls back to model", access: "selected", sameName: true},
		{name: "empty group falls back to model", access: "all", empty: true, sameName: true},
		{name: "disabled group is ignored", access: "all", disabled: true, sameName: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := store.APIKey{ID: uuid.New(), Status: "active", ModelPolicy: defaultPolicy(tc.modelPolicy), SitePolicy: defaultPolicy(tc.sitePolicy)}
			group := store.RouteGroup{ID: uuid.New(), ModelName: "team-model", Enabled: !tc.disabled, Access: tc.access}
			canonical := store.CanonicalModel{ID: uuid.New(), ModelKey: "team-model", Status: "active"}
			service := authServiceWithQueryCallback(t, func(tx *gorm.DB) {
				switch dest := tx.Statement.Dest.(type) {
				case *store.APIKey:
					*dest = key
				case *[]store.RouteGroup:
					*dest = []store.RouteGroup{group}
				case *[]store.RouteGroupMember:
					if !tc.empty {
						*dest = []store.RouteGroupMember{{ID: uuid.New(), GroupID: group.ID}}
					}
				case *[]store.APIKeyRouteGroupPermission:
					if tc.selected {
						*dest = []store.APIKeyRouteGroupPermission{{APIKeyID: key.ID, RouteGroupID: group.ID}}
					}
				case *store.CanonicalModel:
					if !tc.sameName {
						tx.AddError(gorm.ErrRecordNotFound)
						return
					}
					*dest = canonical
				case *[]store.CanonicalModel:
					if tc.sameName {
						*dest = []store.CanonicalModel{canonical}
					}
				case *[]store.APIKeySiteModelPermission, *[]store.APIKeySitePermission, *[]store.APIKeySiteGroupPermission, *[]store.SiteModel, *[]store.CanonicalModelAlias:
				default:
					tx.AddError(gorm.ErrRecordNotFound)
				}
				tx.Statement.RowsAffected = 1
			})
			result, err := service.ResolveAPIKeyRouteAccess(context.Background(), key.ID, "team-model")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if (result.RouteGroup != nil) != tc.wantGroup {
				t.Fatalf("group = %v, want %v", result.RouteGroup, tc.wantGroup)
			}
			if tc.wantGroup && (result.AllowedSiteIDs != nil || result.AllowedSiteModelIDs != nil || !result.Allowed) {
				t.Fatalf("result = %#v", result)
			}
		})
	}
}

func defaultPolicy(value string) string {
	if value == "" {
		return "allow_all"
	}
	return value
}

func TestModelMappingTargetMayBeUsableRouteGroup(t *testing.T) {
	t.Parallel()

	group := store.RouteGroup{ID: uuid.New(), ModelName: "team-model", Enabled: true, Access: store.RouteGroupAccessSelected}
	service := authServiceWithQueryCallback(t, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.RouteGroup:
			*dest = []store.RouteGroup{group}
		case *[]store.RouteGroupMember:
			*dest = []store.RouteGroupMember{{ID: uuid.New(), GroupID: group.ID}}
		case *[]store.APIKeyRouteGroupPermission:
		default:
			tx.AddError(gorm.ErrRecordNotFound)
		}
	})
	rules := []store.APIKeyModelRule{{Pattern: "alias", Target: "team-model", Mode: "hard"}}
	if _, err := service.validateModelRules(context.Background(), rules, "allow_all", nil, modelRuleGroupAccess{selected: []uuid.UUID{group.ID}}); err != nil {
		t.Fatalf("selected group rejected: %v", err)
	}
	if _, err := service.validateModelRules(context.Background(), rules, "allow_all", nil, modelRuleGroupAccess{}); err == nil {
		t.Fatal("unusable group accepted as mapping target")
	}
}

func TestResolveAPIKeyRouteAccessReportsRouteGroupLookupFailure(t *testing.T) {
	t.Parallel()

	lookup := errors.New("lookup failed")
	service := authServiceWithQueryCallback(t, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *store.APIKey:
			*dest = store.APIKey{ID: uuid.New(), Status: "active", ModelPolicy: "allow_all", SitePolicy: "allow_all"}
			tx.Statement.RowsAffected = 1
		case *[]store.RouteGroup:
			tx.AddError(lookup)
		case *[]store.CanonicalModel:
			*dest = []store.CanonicalModel{{ID: uuid.New(), ModelKey: "team-model", Status: "active"}}
			tx.Statement.RowsAffected = 1
		}
	})
	if access, err := service.ResolveAPIKeyRouteAccess(context.Background(), uuid.New(), "team-model"); !errors.Is(err, lookup) || access.Allowed {
		t.Fatalf("access = %#v, error = %v", access, err)
	}
}
