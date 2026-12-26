package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	routeengine "xlyra/server/internal/router"
	"xlyra/server/internal/store"
)

func TestFirstOutputWatchdogKeepsTheFirstOutputTime(t *testing.T) {
	t.Parallel()

	watchdog := newFirstOutputWatchdog(httptest.NewRecorder(), io.NopCloser(nil), time.Minute)
	defer watchdog.Stop()
	if !watchdog.FirstOutputAt().IsZero() {
		t.Fatal("no output was written yet")
	}
	_, _ = watchdog.writer.Write([]byte("a"))
	first := watchdog.FirstOutputAt()
	_, _ = watchdog.writer.Write([]byte("b"))
	if first.IsZero() || !watchdog.FirstOutputAt().Equal(first) {
		t.Fatalf("first output = %v then %v", first, watchdog.FirstOutputAt())
	}
}

func TestFirstOutputIsRecordedOnlyForSuccessfulStreams(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		body  string
		reply attemptReply
		want  bool
	}{
		{"stream", attemptChatStream, chatStreamOK("fine"), true},
		{"buffered", attemptChatBody, attemptReply{body: attemptChatOK}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newRouteGroupFixture(t,
				attemptSite{slug: "a", models: []string{"m-a"}, replies: []attemptReply{failing(http.StatusInternalServerError, attemptServerError)}},
				attemptSite{slug: "b", models: []string{"m-b"}, replies: []attemptReply{tc.reply}},
			)
			f.group.Strategy = "fastest"
			f.member("m-a")
			f.member("m-b")
			f.group.Affinity = "off"
			for range 6 {
				if recorder := f.chat(strings.Replace(tc.body, `"m-a"`, `"team-model"`, 1)); recorder.Code != http.StatusOK {
					t.Fatalf("status = %d %s", recorder.Code, recorder.Body.String())
				}
			}
			plan, err := f.handler.router.Plan(context.Background(), routeengine.CandidateQuery{GroupID: f.group.ID, EndpointType: "openai"})
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			for _, candidate := range append([]routeengine.Candidate{plan.Selected}, plan.Failover...) {
				seen[candidate.Site.Slug] = candidate.Group.Factors != nil && candidate.Group.Factors.FirstOutputMS != nil
			}
			if len(seen) != 2 || seen["a"] || seen["b"] != tc.want {
				t.Fatalf("measured seats = %v", seen)
			}
		})
	}
}

func TestSmartGroupReadsKeyQuotaAndLogsFactors(t *testing.T) {
	t.Parallel()

	f := newRouteGroupFixture(t, chatSite("a", attemptReply{body: attemptChatOK}))
	f.group.Strategy = store.RouteGroupStrategySmart
	f.member("m-a")
	if err := f.handler.db.DB().Callback().Query().After("gorm:query").Register("quota:states", func(tx *gorm.DB) {
		states, ok := tx.Statement.Dest.(*[]store.SiteAPIKeyState)
		if !ok {
			return
		}
		for _, model := range f.harness.siteModels {
			for _, credential := range f.harness.credentials {
				if credential.SiteID == model.SiteID {
					*states = []store.SiteAPIKeyState{{SiteCredentialID: credential.ID, SiteID: credential.SiteID, Enabled: true, Usage: store.JSON(`{"five_hour":{"remaining_percent":5}}`)}}
				}
			}
		}
	}); err != nil {
		t.Fatal(err)
	}

	assertAttemptResponse(t, f.chat(routeGroupChatBody), http.StatusOK, attemptChatOK)

	var metadata struct {
		RouteGroup struct {
			Factors         routeengine.SeatFactors `json:"factors"`
			EffectiveWeight float64                 `json:"effective_weight"`
		} `json:"route_group"`
	}
	if err := json.Unmarshal(f.logs[len(f.logs)-1].Metadata, &metadata); err != nil {
		t.Fatal(err)
	}
	if got := metadata.RouteGroup; got.Factors.Quota != 0.25 || got.EffectiveWeight <= 0 {
		t.Fatalf("route_group = %+v", got)
	}
}
