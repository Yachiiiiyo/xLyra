package store

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSortGatewayCredentialsGoldenOrder(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	type key struct {
		name      string
		priority  float64
		unlimited bool
		remain    int64
		noState   bool
		updated   int
		created   int
	}
	cases := []struct {
		name string
		keys []key
		want []string
	}{
		{"priority beats quota", []key{{name: "a", priority: 1, unlimited: true}, {name: "b", priority: 2, remain: 1}}, []string{"b", "a"}},
		{"quota tier", []key{{name: "none", noState: true}, {name: "known", remain: 5}, {name: "unlimited", unlimited: true}, {name: "unknown", remain: -1}}, []string{"unlimited", "known", "none", "unknown"}},
		{"remaining quota", []key{{name: "a", remain: 5}, {name: "b", remain: 50}, {name: "c", remain: 0}}, []string{"b", "a", "c"}},
		{"newest model binding", []key{{name: "a", updated: 1}, {name: "b", updated: 2, created: 9}}, []string{"b", "a"}},
		{"oldest credential", []key{{name: "a", created: 2}, {name: "b", created: 1}}, []string{"b", "a"}},
		{"id breaks the last tie", []key{{name: "b"}, {name: "a"}}, []string{"a", "b"}},
	}
	ids := map[string]uuid.UUID{}
	names := map[uuid.UUID]string{}
	for index, name := range []string{"a", "b", "c", "none", "known", "unlimited", "unknown"} {
		id := uuid.UUID{15: byte(index + 1)}
		ids[name], names[id] = id, name
	}
	for _, tc := range cases {
		items := make([]GatewayCredential, 0, len(tc.keys))
		for _, k := range tc.keys {
			id := ids[k.name]
			item := GatewayCredential{
				Credential:     SiteCredential{ID: id, RoutingPriority: k.priority, CreatedAt: base.Add(time.Duration(k.created) * time.Hour)},
				ModelUpdatedAt: base.Add(time.Duration(k.updated) * time.Hour),
			}
			if !k.noState {
				item.State = SiteAPIKeyState{SiteCredentialID: id, UnlimitedQuota: k.unlimited}
				if k.remain >= 0 && !k.unlimited {
					item.State.RemainQuota = sql.NullInt64{Int64: k.remain, Valid: true}
				}
			}
			items = append(items, item)
		}
		SortGatewayCredentials(items)
		got := make([]string, 0, len(items))
		for _, item := range items {
			got = append(got, names[item.Credential.ID])
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s: order = %v, want %v", tc.name, got, tc.want)
		}
	}
}
