package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestDeleteMembersBySiteModelsMovesModelRules(t *testing.T) {
	t.Parallel()

	groupID, model, otherModel := uuid.New(), uuid.New(), uuid.New()
	siteModels := []SiteModel{}
	members := []RouteGroupMember{}
	for index, tier := range []int{1, 3, 2, 4} {
		canonicalID := model
		if index == 3 {
			canonicalID = otherModel
		}
		siteModel := SiteModel{ID: uuid.New(), CanonicalID: uuid.NullUUID{UUID: canonicalID, Valid: true}}
		siteModels = append(siteModels, siteModel)
		members = append(members, RouteGroupMember{ID: uuid.New(), GroupID: groupID, Position: index, Tier: tier, SiteModelID: uuid.NullUUID{UUID: siteModel.ID, Valid: true}})
	}
	modelRule := RouteGroupRule{ID: uuid.New(), GroupID: groupID, MemberID: members[0].ID, Scope: RouteGroupRuleScopeModel}
	memberRule := RouteGroupRule{ID: uuid.New(), GroupID: groupID, MemberID: members[0].ID, Scope: RouteGroupRuleScopeMember}
	lonelyRule := RouteGroupRule{ID: uuid.New(), GroupID: groupID, MemberID: members[3].ID, Scope: RouteGroupRuleScopeModel}

	db := storeTransactionGorm(t, "route group members")
	storeReplaceQueryCallback(t, db, func(tx *gorm.DB) {
		tx.Statement.Build("WHERE")
		switch dest := tx.Statement.Dest.(type) {
		case *[]RouteGroupMember:
			if strings.Contains(tx.Statement.SQL.String(), "site_model_id") {
				*dest = []RouteGroupMember{members[0], members[3]}
			} else {
				*dest = slices.Clone(members)
			}
		case *[]RouteGroupRule:
			*dest = []RouteGroupRule{modelRule, memberRule, lonelyRule}
		case *[]SiteModel:
			*dest = slices.Clone(siteModels)
		}
	})
	moved := []RouteGroupRule{}
	storeReplaceUpdateCallback(t, db, func(tx *gorm.DB) {
		if rule, ok := tx.Statement.Dest.(*RouteGroupRule); ok {
			moved = append(moved, *rule)
		}
		tx.Statement.RowsAffected = 1
	})
	deletedRules := []any{}
	storeReplaceDeleteCallback(t, db, func(tx *gorm.DB) {
		tx.Statement.Build("WHERE")
		if _, ok := tx.Statement.Dest.(*RouteGroupRule); ok {
			deletedRules = append(deletedRules, tx.Statement.Vars...)
		}
	})

	if err := NewRouteGroupRepository(db).DeleteMembersBySiteModels(context.Background(), []uuid.UUID{siteModels[0].ID, siteModels[3].ID}); err != nil {
		t.Fatal(err)
	}
	if len(moved) != 1 || moved[0].ID != modelRule.ID || moved[0].MemberID != members[2].ID {
		t.Fatalf("moved rules = %#v", moved)
	}
	if len(deletedRules) != 2 || !slices.Contains(deletedRules, any(memberRule.ID)) || !slices.Contains(deletedRules, any(lonelyRule.ID)) {
		t.Fatalf("deleted rules = %v", deletedRules)
	}
}
