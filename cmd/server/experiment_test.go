package main

import (
	"net/http"
	"testing"

	"connectrpc.com/connect"
	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1/analyticsv1connect"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"
	"google.golang.org/protobuf/proto"

	"github.com/tsutsumi389/nakamise-analytics/db"
)

const (
	home     = analyticsv1.ExperimentTarget_EXPERIMENT_TARGET_HOME_SHELVES
	variantA = analyticsv1.ExperimentVariant_EXPERIMENT_VARIANT_A
	variantB = analyticsv1.ExperimentVariant_EXPERIMENT_VARIANT_B
	seen     = analyticsv1.ExperimentEvent_EXPERIMENT_EVENT_SEEN
	carted   = analyticsv1.ExperimentEvent_EXPERIMENT_EVENT_CARTED
	ordered  = analyticsv1.ExperimentEvent_EXPERIMENT_EVENT_ORDERED
)

// TestExperiment は、実験を始め、見た人と注文を記録し、期間が過ぎてから終える。
func TestExperiment(t *testing.T) {
	app, url := testkit.Serve(t, db.Migrations(), setup)
	as := func(p authn.Principal) analyticsv1connect.ExperimentServiceClient {
		return analyticsv1connect.NewExperimentServiceClient(http.DefaultClient, url, testkit.As(p))
	}
	admin := as(authn.Principal{Subject: "o", Kind: authn.KindStaff, Roles: []string{"admin"}})
	staff := as(authn.Principal{Subject: "p", Kind: authn.KindStaff, Roles: []string{"product_reviewer"}})
	guest := as(authn.Principal{Subject: "g", Kind: authn.KindGuest})
	publish, wait := publisher(t, app)

	status := func() *analyticsv1.ExperimentTargetStatus {
		t.Helper()
		r, err := guest.ListExperimentTargets(t.Context(), connect.NewRequest(&analyticsv1.ListExperimentTargetsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if n := len(r.Msg.GetTargets()); n != 3 || r.Msg.GetTargets()[0].GetCurrent() != variantB {
			t.Fatalf("場所の一覧: got %v", r.Msg)
		}
		return r.Msg.GetTargets()[1]
	}
	start := func(c analyticsv1connect.ExperimentServiceClient, key string, change func(*analyticsv1.StartExperimentRequest)) (*analyticsv1.Experiment, error) {
		req := &analyticsv1.StartExperimentRequest{Target: home, Name: " 棚の順 ", Hypothesis: "見た商品が先のほうが買われる", IdempotencyKey: key}
		if change != nil {
			change(req)
		}
		r, err := c.StartExperiment(t.Context(), connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return r.Msg.GetExperiment(), nil
	}
	choose := func(v analyticsv1.ExperimentVariant) error {
		_, err := admin.ChooseVariant(t.Context(), connect.NewRequest(&analyticsv1.ChooseVariantRequest{Target: home, Variant: v}))
		return err
	}

	if s := status(); s.GetCurrent() != variantA || s.GetRunning() != nil {
		t.Errorf("始める前: got %v", s)
	}
	for name, change := range map[string]func(*analyticsv1.StartExperimentRequest){
		"場所がない":  func(r *analyticsv1.StartExperimentRequest) { r.Target = 0 },
		"名前がない":  func(r *analyticsv1.StartExperimentRequest) { r.Name = " " },
		"割合が小さい": func(r *analyticsv1.StartExperimentRequest) { r.BPercent = 5 },
		"期間が短い":  func(r *analyticsv1.StartExperimentRequest) { r.Days = 6 },
		"期間が長い":  func(r *analyticsv1.StartExperimentRequest) { r.Days = 61 },
	} {
		if _, err := start(admin, "x", change); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := start(staff, "x", nil); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("管理者でない人が始める: got %v", err)
	}
	e, err := start(admin, "k1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.GetName() != "棚の順" || e.GetBPercent() != 50 || e.GetState() != analyticsv1.ExperimentState_EXPERIMENT_STATE_RUNNING || e.GetEndsAt().AsTime().Sub(e.GetStartedAt().AsTime()).Hours() != 14*24 {
		t.Errorf("got %v", e)
	}
	if again, err := start(admin, "k1", nil); err != nil || again.GetId() != e.GetId() {
		t.Errorf("送り直し: got %v, %v", again, err)
	}
	if _, err := start(admin, "k2", nil); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("同じ場所で2つ目: got %v", err)
	}
	if err := choose(variantB); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("実験中に変える: got %v", err)
	}
	if s := status(); s.GetRunning().GetExperimentId() != e.GetId() || s.GetRunning().GetBPercent() != 50 {
		t.Errorf("実験中: got %v", s)
	}

	record := func(event analyticsv1.ExperimentEvent, visitor string, v analyticsv1.ExperimentVariant, order string) {
		t.Helper()
		for range 2 { // 2回送っても、結果は同じ
			if _, err := guest.RecordExperiment(t.Context(), connect.NewRequest(&analyticsv1.RecordExperimentRequest{
				Visits: []*analyticsv1.ExperimentVisit{{ExperimentId: e.GetId(), VisitorId: visitor, Variant: v}}, Event: event, OrderId: order,
			})); err != nil {
				t.Fatal(err)
			}
		}
	}
	buy := func(yen ...int64) *orderv1.OrderConfirmed {
		var list []*orderv1.SellerOrder
		for _, y := range yen {
			list = append(list, &orderv1.SellerOrder{ShopId: "a", TotalYen: y})
		}
		o := order("m", list...)
		publish("", "2026-12-19T03:00:00Z", o)
		return o
	}
	cancel := func(so *orderv1.SellerOrder) {
		publish("a", "2026-12-19T04:00:00Z", &orderv1.SellerOrderCanceled{SellerOrderId: so.GetId()})
	}
	a1, a2, b1, b2, stranger := newID(), newID(), newID(), newID(), newID()
	record(seen, a1, variantA, "")
	record(seen, a2, variantA, "")
	record(seen, b1, variantB, "")
	record(seen, b2, variantB, "")
	record(seen, b2, variantA, "") // 最初に見せたほうを残す
	record(carted, a1, variantA, "")
	record(carted, b1, variantB, "")
	record(carted, stranger, variantB, "")
	gone, half := buy(500), buy(1000, 300)
	cancel(gone.GetSellerOrders()[0])
	cancel(half.GetSellerOrders()[1])
	record(ordered, a1, variantA, gone.GetOrderId())
	record(ordered, b1, variantB, half.GetOrderId())
	record(ordered, b1, variantB, buy(2000).GetOrderId())
	record(ordered, stranger, variantB, buy(9000).GetOrderId()) // 見ていない人
	record(ordered, b2, variantB, newID())                      // 支払いが済まなかった注文
	wait()

	get := func() *analyticsv1.GetExperimentResponse {
		t.Helper()
		r, err := staff.GetExperiment(t.Context(), connect.NewRequest(&analyticsv1.GetExperimentRequest{ExperimentId: e.GetId()}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg
	}
	want := &analyticsv1.ExperimentResult{
		A: &analyticsv1.VariantResult{Visitors: 2, Carted: 1}, B: &analyticsv1.VariantResult{Visitors: 2, Carted: 1, Buyers: 1, Orders: 2, SalesYen: 3000},
		Verdict: analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_IN_PROGRESS,
	}
	if got := get().GetResult(); !proto.Equal(got, want) {
		t.Errorf("途中の結果:\ngot  %v\nwant %v", got, want)
	}

	// 期間が過ぎると、始める前の見せ方に戻り、記録も止まる。
	if _, err := app.DB.Exec(t.Context(), `UPDATE experiments SET started_at = now() - interval '14 days', ends_at = now()`); err != nil {
		t.Fatal(err)
	}
	record(seen, stranger, variantB, "")
	record(carted, a2, variantA, "")
	record(ordered, a2, variantA, half.GetOrderId())
	if s := status(); s.GetCurrent() != variantA || s.GetRunning() != nil {
		t.Errorf("期間の後: got %v", s)
	}
	want.Verdict = analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_TOO_FEW
	if got := get(); !proto.Equal(got.GetResult(), want) || got.GetExperiment().GetState() != analyticsv1.ExperimentState_EXPERIMENT_STATE_AWAITING_DECISION {
		t.Errorf("期間の後: got %v", got)
	}

	finish := func(c analyticsv1connect.ExperimentServiceClient, v analyticsv1.ExperimentVariant) (*analyticsv1.FinishExperimentResponse, error) {
		r, err := c.FinishExperiment(t.Context(), connect.NewRequest(&analyticsv1.FinishExperimentRequest{ExperimentId: e.GetId(), Adopt: v}))
		if err != nil {
			return nil, err
		}
		return r.Msg, nil
	}
	if _, err := finish(staff, variantB); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("管理者でない人が終える: got %v", err)
	}
	if _, err := finish(admin, 0); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("採るほうがない: got %v", err)
	}
	done, err := finish(admin, variantB)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(done.GetResult(), want) || done.GetExperiment().GetAdopted() != variantB {
		t.Errorf("終えた結果: got %v", done)
	}
	if _, err := finish(admin, variantA); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("2回終える: got %v", err)
	}
	var left int
	if err := app.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM experiment_visitors) + (SELECT count(*) FROM experiment_orders)`).Scan(&left); err != nil || left != 0 {
		t.Errorf("ブラウザーごとの記録が残っています: %d, %v", left, err)
	}
	if got := get(); !proto.Equal(got.GetResult(), want) || got.GetExperiment().GetState() != analyticsv1.ExperimentState_EXPERIMENT_STATE_FINISHED {
		t.Errorf("記録を消した後: got %v", got)
	}
	if s := status(); s.GetCurrent() != variantB || s.GetRunning() != nil {
		t.Errorf("採った後: got %v", s)
	}
	if err := choose(variantA); err != nil || status().GetCurrent() != variantA {
		t.Errorf("元に戻す: %v", err)
	}

	// 途中で終えた実験は、判定しない。
	first := e.GetId()
	if e, err = start(admin, "k3", nil); err != nil {
		t.Fatal(err)
	}
	if done, err = finish(admin, variantA); err != nil || done.GetResult().GetVerdict() != analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_IN_PROGRESS {
		t.Errorf("途中で終える: got %v, %v", done, err)
	}
	list := func(token string) *analyticsv1.ListExperimentsResponse {
		t.Helper()
		r, err := staff.ListExperiments(t.Context(), connect.NewRequest(&analyticsv1.ListExperimentsRequest{PageSize: 1, PageToken: token}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg
	}
	page1 := list("")
	page2 := list(page1.GetNextPageToken())
	if page1.GetExperiments()[0].GetId() != e.GetId() || page2.GetExperiments()[0].GetId() != first || page2.GetNextPageToken() != "" {
		t.Errorf("一覧: got %v, %v", page1, page2)
	}

	// 決められた人だけが使える。
	if _, err := guest.GetExperiment(t.Context(), connect.NewRequest(&analyticsv1.GetExperimentRequest{ExperimentId: first})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("お客さまが結果を見る: got %v", err)
	}
	if _, err := admin.RecordExperiment(t.Context(), connect.NewRequest(&analyticsv1.RecordExperimentRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("運営が記録する: got %v", err)
	}
	if _, err := guest.RecordExperiment(t.Context(), connect.NewRequest(&analyticsv1.RecordExperimentRequest{Event: ordered, OrderId: "x"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("注文のIDが違う: got %v", err)
	}
}
