package main

import (
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1/analyticsv1connect"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/tsutsumi389/nakamise-analytics/db"
)

// TestImageTest は、商品の写真のテストを写し、見た人、開いた人、その商品を買った人を数え、終わったら集計だけを残す。
func TestImageTest(t *testing.T) {
	app, url := testkit.Serve(t, db.Migrations(), setup)
	as := func(p authn.Principal) analyticsv1connect.ExperimentServiceClient {
		return analyticsv1connect.NewExperimentServiceClient(http.DefaultClient, url, testkit.As(p))
	}
	seller := as(authn.Principal{Subject: "s", Kind: authn.KindSeller, ShopIDs: []string{"a"}})
	staff := as(authn.Principal{Subject: "o", Kind: authn.KindStaff, Roles: []string{"admin"}})
	guest := as(authn.Principal{Subject: "g", Kind: authn.KindGuest})
	publish, wait := publisher(t, app)

	const at = "2026-12-19T03:00:00Z"
	bowl, plate, now := newID(), newID(), time.Now()
	test := func(change func(*catalogv1.ImageTest)) *catalogv1.ImageTestChanged {
		res := &catalogv1.ImageTest{Id: newID(), ShopId: "a", ProductId: bowl, StartedAt: timestamppb.New(now.Add(-time.Hour)), EndsAt: timestamppb.New(now.Add(time.Hour))}
		if change != nil {
			change(res)
		}
		return &catalogv1.ImageTestChanged{Test: res}
	}
	finished := func(e *catalogv1.ImageTestChanged, v catalogv1.ImageVariant) *catalogv1.ImageTestChanged {
		res := proto.CloneOf(e)
		res.Test.FinishedAt, res.Test.Adopted = timestamppb.New(now), v
		return res
	}
	e, second := test(nil), test(func(x *catalogv1.ImageTest) { x.ProductId = plate })
	early := test(func(x *catalogv1.ImageTest) { x.ProductId = newID() })
	publish("a", at, e)
	publish("a", at, second)             // 写真のテストは、同時にいくつも行える
	publish("a", at, finished(early, 0)) // 終わりが先に届く
	publish("a", "2026-12-19T02:00:00Z", early)
	wait()

	result := func(c analyticsv1connect.ExperimentServiceClient, shop, id string) (*analyticsv1.GetImageTestResultResponse, error) {
		r, err := c.GetImageTestResult(t.Context(), connect.NewRequest(&analyticsv1.GetImageTestResultRequest{ShopId: shop, TestId: id}))
		if err != nil {
			return nil, err
		}
		return r.Msg, nil
	}
	record := func(event analyticsv1.ExperimentEvent, id, visitor string, v analyticsv1.ExperimentVariant, order string) {
		t.Helper()
		for range 2 {
			if _, err := guest.RecordExperiment(t.Context(), connect.NewRequest(&analyticsv1.RecordExperimentRequest{
				Visits: []*analyticsv1.ExperimentVisit{{ExperimentId: id, VisitorId: visitor, Variant: v}}, Event: event, OrderId: order,
			})); err != nil {
				t.Fatal(err)
			}
		}
	}
	buy := func(lines ...*orderv1.OrderLine) *orderv1.OrderConfirmed {
		o := order("m", &orderv1.SellerOrder{ShopId: "a", TotalYen: 9999, Lines: lines})
		publish("", at, o)
		return o
	}
	const opened = analyticsv1.ExperimentEvent_EXPERIMENT_EVENT_OPENED
	id, a1, a2, b1, b2 := e.GetTest().GetId(), newID(), newID(), newID(), newID()
	record(opened, id, a2, variantA, "") // 一覧で見る前に開いたものは数えない
	record(seen, id, a1, variantA, "")
	record(seen, id, a2, variantA, "")
	record(seen, id, b1, variantB, "")
	record(seen, id, b2, variantB, "")
	record(opened, id, a1, variantA, "")
	record(opened, id, b1, variantB, "")
	record(opened, id, b2, variantB, "")
	record(carted, id, b1, variantB, "")
	record(ordered, id, b1, variantB, buy(line(bowl, "茶碗", 2, 2000, 200), line(plate, "皿", 1, 700, 0)).GetOrderId())
	record(ordered, id, a1, variantA, buy(line(plate, "皿", 1, 700, 0)).GetOrderId()) // ほかの商品だけを買った
	gone := buy(line(bowl, "茶碗", 1, 1000, 0))
	publish("a", at, &orderv1.SellerOrderCanceled{SellerOrderId: gone.GetSellerOrders()[0].GetId()})
	record(ordered, id, b2, variantB, gone.GetOrderId())
	wait()

	want := &analyticsv1.GetImageTestResultResponse{
		A:       &analyticsv1.ImageVariantResult{Visitors: 2, Opened: 1},
		B:       &analyticsv1.ImageVariantResult{Visitors: 2, Opened: 2, Carted: 1, Buyers: 1, SalesYen: 1800},
		Verdict: analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_IN_PROGRESS,
	}
	if got, err := result(seller, "a", id); err != nil || !proto.Equal(got, want) {
		t.Errorf("途中の結果:\ngot  %v, %v\nwant %v", got, err, want)
	}
	if _, err := result(seller, "b", id); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("ほかの店舗を指定する: got %v", err)
	}
	other := as(authn.Principal{Subject: "s2", Kind: authn.KindSeller, ShopIDs: []string{"b"}})
	if _, err := result(other, "b", id); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("ほかの店舗のテストを見る: got %v", err)
	}

	// 購入画面の実験とは混ざらない。
	if r, err := staff.ListExperiments(t.Context(), connect.NewRequest(&analyticsv1.ListExperimentsRequest{})); err != nil || len(r.Msg.GetExperiments()) != 0 {
		t.Errorf("実験の一覧: got %v, %v", r, err)
	}
	if _, err := staff.FinishExperiment(t.Context(), connect.NewRequest(&analyticsv1.FinishExperimentRequest{ExperimentId: id, Adopt: variantA})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("運営が実験として終える: got %v", err)
	}

	publish("a", at, finished(e, catalogv1.ImageVariant_IMAGE_VARIANT_B))
	publish("a", at, finished(e, 0)) // 後から届いたもので変えない
	wait()
	record(seen, id, newID(), variantA, "")
	if got, err := result(seller, "a", id); err != nil || !proto.Equal(got, want) {
		t.Errorf("終えた結果: got %v, %v", got, err)
	}
	if got, err := result(seller, "a", early.GetTest().GetId()); err != nil || got.GetA().GetVisitors() != 0 {
		t.Errorf("終わりが先に届いたテスト: got %v, %v", got, err)
	}
	var left int
	if err := app.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM experiment_visitors) + (SELECT count(*) FROM experiment_orders)`).Scan(&left); err != nil || left != 0 {
		t.Errorf("ブラウザーごとの記録が残っています: %d, %v", left, err)
	}
}
