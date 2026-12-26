package store

import (
	"context"
	"testing"
	"time"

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

func TestUsableRouteKeysRespectKeyEndpointLimits(t *testing.T) {
	t.Parallel()

	siteID, modelID := uuid.New(), uuid.New()
	credential := SiteCredential{ID: uuid.New(), SiteID: siteID, CredentialType: CredentialTypeAPIKey, EncryptedSecret: "x"}
	row := RouteCandidateRow{SiteID: siteID, SiteModelID: modelID, SiteType: "openai", SupportedEndpointTypes: []string{"openai"}}
	for raw, want := range map[string]int{
		`{}`: 1,
		`{"endpoint_override":{"mode":"disabled"}}`:                                    0,
		`{"endpoint_override":{"mode":"allowlist","endpoint_types":["openai-image"]}}`: 0,
		`{"endpoint_override":{"mode":"allowlist","endpoint_types":["openai"]}}`:       1,
	} {
		binding := SiteAPIKeyModel{SiteID: siteID, SiteCredentialID: credential.ID, SiteModelID: uuid.NullUUID{UUID: modelID, Valid: true}, Available: true, Enabled: true, Raw: JSON(raw)}
		static := routeStatic{credentials: []SiteCredential{credential}, apiKeyModels: []SiteAPIKeyModel{binding}}
		dynamic := routeDynamic{keyStates: []SiteAPIKeyState{{SiteCredentialID: credential.ID, SiteID: siteID, Enabled: true}}}
		if got := len(usableRouteKeys(row, static, dynamic, time.Now())); got != want {
			t.Errorf("%s: keys = %d, want %d", raw, got, want)
		}
	}
}
