package router

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"xlyra/server/internal/store"
)

func TestApplyRouteGroupInput(t *testing.T) {
	t.Parallel()

	short := 999
	none, excessive := 0, 21
	for name, mutate := range map[string]func(*RouteGroupInput){
		"missing name":       func(input *RouteGroupInput) { input.Name = " " },
		"missing model name": func(input *RouteGroupInput) { input.ModelName = "" },
		"unknown strategy":   func(input *RouteGroupInput) { input.Strategy = "random" },
		"unknown access":     func(input *RouteGroupInput) { input.Access = "none" },
		"short timeout":      func(input *RouteGroupInput) { input.FirstOutputTimeoutMS = &short },
		"no attempts":        func(input *RouteGroupInput) { input.MaxAttempts = &none },
		"too many attempts":  func(input *RouteGroupInput) { input.MaxAttempts = &excessive },
	} {
		input := RouteGroupInput{Name: "g", ModelName: "team-model"}
		mutate(&input)
		var groupErr *RouteGroupError
		if err := applyRouteGroupInput(&store.RouteGroup{}, input); !errors.As(err, &groupErr) || groupErr.Code != RouteGroupErrorInvalid {
			t.Fatalf("%s: error = %v", name, err)
		}
	}
	group := store.RouteGroup{}
	if err := applyRouteGroupInput(&group, RouteGroupInput{Name: "g", ModelName: "Team-Model"}); err != nil {
		t.Fatal(err)
	}
	if group.ModelName != "team-model" || group.Strategy != store.RouteGroupStrategyWeighted || group.Access != store.RouteGroupAccessAll {
		t.Fatalf("group = %#v", group)
	}
}

func TestApplyRouteGroupInputMaxAttempts(t *testing.T) {
	t.Parallel()

	input := RouteGroupInput{Name: "g", ModelName: "team-model"}
	group := store.RouteGroup{}
	apply := func(value *int) int {
		t.Helper()
		input.MaxAttempts = value
		if err := applyRouteGroupInput(&group, input); err != nil {
			t.Fatal(err)
		}
		return group.MaxAttempts
	}
	if got := apply(nil); got != store.RouteGroupDefaultMaxAttempts {
		t.Fatalf("create default = %d", got)
	}
	for _, value := range []int{1, 20} {
		if got := apply(&value); got != value {
			t.Fatalf("max_attempts = %d, want %d", got, value)
		}
		if got := apply(nil); got != value {
			t.Fatalf("kept max_attempts = %d, want %d", got, value)
		}
	}
}

func TestCheckRouteGroupMembersRejectsInvalidShapes(t *testing.T) {
	t.Parallel()

	id := uuid.New()
	valid := RouteGroupMemberInput{Tier: 1, Weight: 1, CanonicalModelID: id}
	for name, mutate := range map[string]func(*RouteGroupMemberInput){
		"foreign id":             func(input *RouteGroupMemberInput) { input.ID = uuid.New() },
		"tier":                   func(input *RouteGroupMemberInput) { input.Tier = routeGroupMaxTier + 1 },
		"weight":                 func(input *RouteGroupMemberInput) { input.Weight = 0 },
		"weight too large":       func(input *RouteGroupMemberInput) { input.Weight = routeGroupMaxWeight + 1 },
		"two targets":            func(input *RouteGroupMemberInput) { input.SiteModelID = id },
		"no target":              func(input *RouteGroupMemberInput) { input.CanonicalModelID = uuid.Nil },
		"credential without one": func(input *RouteGroupMemberInput) { input.SiteCredentialID = id },
	} {
		input := valid
		mutate(&input)
		var groupErr *RouteGroupError
		if _, err := checkRouteGroupMembers(context.Background(), nil, []RouteGroupMemberInput{input}, nil); !errors.As(err, &groupErr) {
			t.Fatalf("%s: error = %v", name, err)
		}
	}
	for _, count := range []int{0, routeGroupMaxMembers + 1} {
		if _, err := checkRouteGroupMembers(context.Background(), nil, make([]RouteGroupMemberInput, count), nil); err == nil {
			t.Fatalf("%d members accepted", count)
		}
	}
}

func assertRouteGroupErrorCode(t *testing.T, err error, want string) {
	t.Helper()

	var groupErr *RouteGroupError
	if !errors.As(err, &groupErr) {
		if want != "" || err != nil {
			t.Fatalf("error = %v, want code %q", err, want)
		}
		return
	}
	if groupErr.Code != want {
		t.Fatalf("code = %q, want %q", groupErr.Code, want)
	}
}

func TestCheckRouteGroupName(t *testing.T) {
	t.Parallel()

	own := store.RouteGroup{ID: uuid.New(), ModelName: "team-model"}
	canonical := store.CanonicalModel{ID: uuid.New(), ModelKey: "team-model", Status: "active"}
	for _, tc := range []struct {
		name     string
		existing []store.RouteGroup
		model    bool
		alias    bool
		want     string
	}{
		{name: "free name"},
		{name: "own name", existing: []store.RouteGroup{own}},
		{name: "taken", existing: []store.RouteGroup{{ID: uuid.New(), ModelName: "team-model"}}, want: RouteGroupErrorNameTaken},
		{name: "same as a model", model: true},
		{name: "same as an alias", alias: true, want: RouteGroupErrorAliasConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := routerServiceWithQueryInterceptor(t, func(tx *gorm.DB) {
				switch dest := tx.Statement.Dest.(type) {
				case *[]store.RouteGroup:
					*dest = tc.existing
				case *[]store.CanonicalModel:
					if tc.model {
						*dest = []store.CanonicalModel{canonical}
						tx.RowsAffected = 1
					}
				case *store.CanonicalModel:
					*dest = canonical
				case *store.CanonicalModelAlias:
					if !tc.alias {
						tx.AddError(gorm.ErrRecordNotFound)
						return
					}
					*dest = store.CanonicalModelAlias{ID: uuid.New(), CanonicalModelID: canonical.ID, NormalizedAlias: "team-model"}
				}
			})
			assertRouteGroupErrorCode(t, checkRouteGroupName(context.Background(), service.db.DB(), own), tc.want)
		})
	}
}

func TestRouteGroupCredentialMustBeBoundToSiteModel(t *testing.T) {
	t.Parallel()

	site := store.Site{ID: uuid.New(), SiteType: "newapi", Status: "active"}
	model := store.SiteModel{ID: uuid.New(), SiteID: site.ID, Status: "active", CanonicalID: uuid.NullUUID{UUID: uuid.New(), Valid: true}}
	bound := store.SiteCredential{ID: uuid.New(), SiteID: site.ID, CredentialType: "api_key"}
	other := store.SiteCredential{ID: uuid.New(), SiteID: site.ID, CredentialType: "api_key"}
	for _, tc := range []struct {
		name       string
		siteType   string
		bindings   bool
		credential uuid.UUID
		want       string
	}{
		{name: "bound", siteType: "newapi", bindings: true, credential: bound.ID},
		{name: "unbound", siteType: "newapi", bindings: true, credential: other.ID, want: RouteGroupErrorInvalid},
		{name: "newapi without bindings", siteType: "newapi", credential: bound.ID, want: RouteGroupErrorInvalid},
		{name: "site wide key", siteType: "openai", credential: other.ID},
		{name: "foreign key", siteType: "openai", credential: uuid.New(), want: RouteGroupErrorInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := routerServiceWithQueryInterceptor(t, func(tx *gorm.DB) {
				switch dest := tx.Statement.Dest.(type) {
				case *store.SiteModel:
					*dest = model
				case *store.Site:
					*dest = site
					dest.SiteType = tc.siteType
				case *[]store.SiteAPIKeyModel:
					if tc.bindings {
						*dest = []store.SiteAPIKeyModel{{SiteCredentialID: bound.ID, SiteModelID: uuid.NullUUID{UUID: model.ID, Valid: true}}}
					}
				case *[]store.SiteCredential:
					*dest = []store.SiteCredential{bound, other}
				}
			})
			members, err := checkRouteGroupMembers(context.Background(), service.db.DB(), []RouteGroupMemberInput{{Tier: 1, Weight: 1, SiteModelID: model.ID, SiteCredentialID: tc.credential}}, nil)
			assertRouteGroupErrorCode(t, err, tc.want)
			if err == nil && (len(members) != 1 || members[0].SiteCredentialID.UUID != tc.credential) {
				t.Fatalf("members = %#v", members)
			}
		})
	}
}

func TestRouteGroupUsageShares(t *testing.T) {
	t.Parallel()

	group := store.RouteGroup{ID: uuid.New()}
	members := []store.RouteGroupMember{{ID: uuid.New(), GroupID: group.ID}, {ID: uuid.New(), GroupID: group.ID, Position: 1}}
	counts := []int64{4, 3, 1}
	service := routerServiceWithQueryInterceptor(t, func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *[]store.RouteGroup:
			*dest = []store.RouteGroup{group}
		case *[]store.RouteGroupMember:
			*dest = append([]store.RouteGroupMember(nil), members...)
		case *int64:
			*dest, counts = counts[0], counts[1:]
			tx.RowsAffected = 1
		}
	})
	usage, err := service.RouteGroupUsage(context.Background(), group.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Total != 4 || usage.WindowHours != 24 || len(usage.Members) != 2 || usage.Members[0].Share != 0.75 || usage.Members[1].Share != 0.25 {
		t.Fatalf("usage = %#v", usage)
	}
}
