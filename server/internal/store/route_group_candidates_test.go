package store

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestRouteGroupCandidatesWarmQueriesDoNotGrowWithMembers(t *testing.T) {
	t.Parallel()

	warm := func(memberCount int) int {
		f := newSnapshotFixture(t)
		groupID := uuid.New()
		members := []RouteGroupMember{}
		for index := range memberCount {
			members = append(members, RouteGroupMember{ID: uuid.New(), GroupID: groupID, Position: index, Tier: 1, Weight: 1, Enabled: true, CanonicalModelID: uuid.NullUUID{UUID: uuid.New(), Valid: true}})
		}
		if err := f.store.db.Callback().Query().After("gorm:query").Register("route-group:query", func(tx *gorm.DB) {
			switch dest := tx.Statement.Dest.(type) {
			case *[]RouteGroup:
				*dest = []RouteGroup{{ID: groupID, ModelName: "g", Enabled: true}}
			case *[]RouteGroupMember:
				*dest = append([]RouteGroupMember(nil), members...)
			}
		}); err != nil {
			t.Fatal(err)
		}
		load := func() {
			if _, err := f.store.RouteGroupCandidates(context.Background(), groupID); err != nil {
				t.Fatal(err)
			}
		}
		load()
		before := f.count()
		load()
		return f.count() - before
	}
	if one, many := warm(1), warm(5); one != many || one == 0 {
		t.Fatalf("warm queries: 1 member = %d, 5 members = %d", one, many)
	}
}
