package backup

import (
	"archive/zip"
	"io"
	"path"
	"slices"
	"testing"
	"time"

	"xlyra/server/internal/store"
)

func TestManifestWithoutRouteGroupTablesStillValid(t *testing.T) {
	sections := []string{sectionGatewaySites, sectionGatewayKeys}
	old := slices.DeleteFunc(TablesOf(sections), isRouteGroupTable)
	value := manifest{App: backupAppName, Payload: backupPayload, FormatVersion: 4, Sections: sections, Tables: old}
	if err := validateManifest(value); err != nil {
		t.Fatalf("old archive: %v", err)
	}
	value.Tables = TablesOf(sections)
	if err := validateManifest(value); err != nil {
		t.Fatalf("current archive: %v", err)
	}
	value.Tables = append(slices.Clone(old), "route_groups")
	if err := validateManifest(value); err == nil {
		t.Fatal("partial route group tables accepted")
	}
}

func TestRouteGroupRowsSkipMissingParents(t *testing.T) {
	tables := map[string][]map[string]any{
		"route_groups":     {{"id": "g"}},
		"canonical_models": {{"id": "c"}},
		"site_models":      {{"id": "s"}},
		"site_credentials": {{"id": "k"}},
		"api_keys":         {{"id": "a"}},
	}
	members := routeGroupRowsWithParents("route_group_members", []map[string]any{
		{"id": "1", "group_id": "g", "canonical_model_id": "c"},
		{"id": "2", "group_id": "g", "site_model_id": "s", "site_credential_id": "k"},
		{"id": "3", "group_id": "missing", "canonical_model_id": "c"},
		{"id": "4", "group_id": "g", "canonical_model_id": "missing"},
		{"id": "5", "group_id": "g", "site_model_id": "s", "site_credential_id": "missing"},
	}, tables)
	if len(members) != 2 || members[0]["id"] != "1" || members[1]["id"] != "2" {
		t.Fatalf("members = %v", members)
	}
	permissions := routeGroupRowsWithParents("api_key_route_group_permissions", []map[string]any{
		{"api_key_id": "a", "route_group_id": "g"},
		{"api_key_id": "missing", "route_group_id": "g"},
		{"api_key_id": "a", "route_group_id": "missing"},
	}, tables)
	if len(permissions) != 1 {
		t.Fatalf("permissions = %v", permissions)
	}
}

func TestParseArchiveRouteGroups(t *testing.T) {
	t.Parallel()

	sections := []string{sectionGatewaySites, sectionGatewayKeys}
	write := func(tables []string) string {
		return writeArchiveFixture(t, func(zw *zip.Writer) {
			if err := writeArchiveJSONFile(zw, "manifest.json", manifest{FormatVersion: currentFormatVersion, App: backupAppName, Payload: backupPayload, CreatedAt: time.Now().UTC(), Sections: sections, Tables: tables}); err != nil {
				t.Fatal(err)
			}
			if err := writeArchiveJSONFile(zw, "config.json", map[string]any{}); err != nil {
				t.Fatal(err)
			}
			for _, table := range tables {
				file, err := zw.Create(path.Join("database", table+".jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				if table == "route_groups" {
					if _, err := io.WriteString(file, "{\"id\":\"g\",\"model_name\":\"team-model\"}\n"); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
	for _, tc := range []struct {
		name   string
		tables []string
		rows   int
	}{
		{name: "current archive", tables: TablesOf(sections), rows: 1},
		{name: "archive from before route groups", tables: slices.DeleteFunc(TablesOf(sections), isRouteGroupTable)},
		{name: "archive from before route group rules", tables: slices.DeleteFunc(TablesOf(sections), func(table string) bool { return table == "route_group_rules" }), rows: 1},
	} {
		payload, dump, err := parseArchive(write(tc.tables))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if err := validateManifest(payload.Manifest); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if err := validateDumpTables(dump); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(dump.Tables["route_groups"]) != tc.rows {
			t.Fatalf("%s: route groups = %v", tc.name, dump.Tables["route_groups"])
		}
	}
}

func TestImportRouteGroupsWithoutAffinityDefaultsToAuto(t *testing.T) {
	rows := routeGroupRowsWithParents("route_groups", []map[string]any{
		{"id": "old"},
		{"id": "empty", "affinity": ""},
		{"id": "kept", "affinity": "off", "max_attempts": float64(3)},
	}, nil)
	attempts := []any{rows[0]["max_attempts"], rows[1]["max_attempts"], rows[2]["max_attempts"]}
	if !slices.Equal(attempts, []any{store.RouteGroupDefaultMaxAttempts, store.RouteGroupDefaultMaxAttempts, float64(3)}) {
		t.Fatalf("max_attempts = %v", attempts)
	}
	got := []any{rows[0]["affinity"], rows[1]["affinity"], rows[2]["affinity"]}
	if !slices.Equal(got, []any{"auto", "auto", "off"}) {
		t.Fatalf("affinity = %v", got)
	}
	if slices.Contains(TablesOf([]string{sectionGatewaySites, sectionGatewayKeys}), "route_affinities") {
		t.Fatal("route affinities must not be backed up")
	}
	if _, ok := backupTableByName("route_affinities"); ok {
		t.Fatal("route affinities must not be backed up")
	}
}

func TestImportRouteGroupRulesDropsDanglingRows(t *testing.T) {
	tables := map[string][]map[string]any{
		"route_groups": {{"id": "g"}},
		"route_group_members": {
			{"id": "kept", "group_id": "g"},
			{"id": "orphan", "group_id": "gone"},
		},
	}
	rows := routeGroupRowsWithParents("route_group_rules", []map[string]any{
		{"id": "ok", "group_id": "g", "member_id": "kept"},
		{"id": "no-group", "group_id": "gone", "member_id": "kept"},
		{"id": "no-member", "group_id": "g", "member_id": "gone"},
		{"id": "dropped-member", "group_id": "g", "member_id": "orphan"},
	}, tables)
	if len(rows) != 1 || rows[0]["id"] != "ok" {
		t.Fatalf("rules = %v", rows)
	}
	if _, ok := backupTableByName("route_group_rules"); !ok {
		t.Fatal("route group rules must be backed up")
	}
	if slices.Index(importDeleteOrder, "route_group_rules") > slices.Index(importDeleteOrder, "route_group_members") {
		t.Fatal("rules must be cleared before members")
	}
}

func TestImportRouteGroupRulesWithoutScopeDefaultsToMember(t *testing.T) {
	tables := map[string][]map[string]any{
		"route_groups":        {{"id": "g"}},
		"route_group_members": {{"id": "m", "group_id": "g"}},
	}
	rows := routeGroupRowsWithParents("route_group_rules", []map[string]any{
		{"id": "old", "group_id": "g", "member_id": "m"},
		{"id": "empty", "group_id": "g", "member_id": "m", "scope": ""},
		{"id": "kept", "group_id": "g", "member_id": "m", "scope": "model"},
	}, tables)
	if len(rows) != 3 {
		t.Fatalf("rules = %v", rows)
	}
	got := []any{rows[0]["scope"], rows[1]["scope"], rows[2]["scope"]}
	if !slices.Equal(got, []any{"member", "member", "model"}) {
		t.Fatalf("scope = %v", got)
	}
}
