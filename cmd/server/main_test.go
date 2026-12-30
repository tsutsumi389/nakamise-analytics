package main

import (
	"net/http"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1/analyticsv1connect"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/event"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"
	"google.golang.org/protobuf/proto"

	"github.com/tsutsumi389/nakamise-analytics/db"
)

func newID() string { return uuid.NewV7().String() }

// publisher は、時刻を決めてイベントを送る関数と、すべて処理されるまで待つ関数を返す。
func publisher(t *testing.T, app *app.App) (publish func(shop, at string, m proto.Message), wait func()) {
	sent := 0
	publish = func(shop, at string, m proto.Message) {
		t.Helper()
		when, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		sent++
		if err := postgres.InTx(t.Context(), app.DB, func(tx pgx.Tx) error { return event.NewOutbox("order").Add(t.Context(), tx, shop, when, m) }); err != nil {
			t.Fatal(err)
		}
	}
	wait = func() {
		t.Helper()
		testkit.Eventually(t, "イベントの処理", func() bool {
			var n int
			return app.DB.QueryRow(t.Context(), `SELECT count(*) FROM kit.inbox`).Scan(&n) == nil && n == sent
		})
	}
	return publish, wait
}

func line(id, name string, n, yen, off int64) *orderv1.OrderLine {
	return &orderv1.OrderLine{ProductId: id, ProductName: name, Quantity: n, AmountYen: yen, DiscountYen: off}
}

func order(buyer string, list ...*orderv1.SellerOrder) *orderv1.OrderConfirmed {
	for _, so := range list {
		so.Id = newID()
	}
	return &orderv1.OrderConfirmed{OrderId: newID(), BuyerSubject: buyer, SellerOrders: list}
}

// TestReport は、12月10日から19日までを、その前の10日間と比べる。
func TestReport(t *testing.T) {
	app, url := testkit.Serve(t, db.Migrations(), setup)
	as := func(p authn.Principal) analyticsv1connect.AnalyticsServiceClient {
		return analyticsv1connect.NewAnalyticsServiceClient(http.DefaultClient, url, testkit.As(p))
	}
	shop := as(authn.Principal{Subject: "s", Kind: authn.KindSeller, ShopIDs: []string{"a"}})
	staff := as(authn.Principal{Subject: "o", Kind: authn.KindStaff})
	publish, wait := publisher(t, app)
	bowl, plate := newID(), newID()
	canceled := order("m2", &orderv1.SellerOrder{ShopId: "a", ShopName: "新しい名前", TotalYen: 500, Lines: []*orderv1.OrderLine{line(bowl, "茶碗（新）", 1, 500, 0)}})
	publish("a", "2026-12-19T14:59:59Z", &orderv1.SellerOrderCanceled{SellerOrderId: canceled.GetSellerOrders()[0].GetId(), RefundYen: 300, Points: 100, MallDiscountYen: 100})   // 注文より先に届く
	publish("", "2026-12-09T14:59:59Z", order("m1", &orderv1.SellerOrder{ShopId: "a", ShopName: "店", TotalYen: 1000, Lines: []*orderv1.OrderLine{line(bowl, "茶碗", 1, 1000, 0)}})) // 日本時間の9日
	publish("", "2026-12-09T15:00:00Z", order("m1",                                                                                                                               // 日本時間の10日
		&orderv1.SellerOrder{ShopId: "a", ShopName: "店", TotalYen: 2700, MallDiscountYen: 200, Points: 50, Lines: []*orderv1.OrderLine{line(bowl, "茶碗", 1, 1000, 100), line(bowl, "茶碗", 1, 1000, 100), line(plate, "皿", 3, 900, 0)}},
		&orderv1.SellerOrder{ShopId: "b", ShopName: "隣の店", TotalYen: 9000, Lines: []*orderv1.OrderLine{line(newID(), "壺", 1, 9000, 0)}}))
	publish("", "2026-12-19T14:59:59Z", canceled)
	publish("a", "2026-12-15T00:00:00Z", &orderv1.ReturnCompleted{ReturnId: newID(), RefundYen: 900})
	publish("a", "2026-12-15T00:00:00Z", &orderv1.ReturnCompleted{ReturnId: newID()}) // 受け入れなかった
	publish("", "2026-12-19T15:00:00Z", order("m3", &orderv1.SellerOrder{ShopId: "a", TotalYen: 1}))
	wait()

	get := func(c analyticsv1connect.AnalyticsServiceClient, shop, from, to string) (*analyticsv1.GetShopReportResponse, error) {
		r, err := c.GetShopReport(t.Context(), connect.NewRequest(&analyticsv1.GetShopReportRequest{ShopId: shop, Period: &analyticsv1.Period{From: from, To: to}}))
		if err != nil {
			return nil, err
		}
		return r.Msg, nil
	}
	r, err := get(shop, "a", "2026-12-10", "2026-12-19")
	if err != nil {
		t.Fatal(err)
	}
	if want := (&analyticsv1.Totals{Orders: 2, Units: 6, SalesYen: 3200, RefundYen: 1400, Buyers: 2, RepeatBuyers: 1, MallDiscountYen: 250}); !proto.Equal(r.GetTotals(), want) {
		t.Errorf("got %v, want %v", r.GetTotals(), want)
	}
	if want := (&analyticsv1.Totals{Orders: 1, Units: 1, SalesYen: 1000, Buyers: 1}); !proto.Equal(r.GetPrevious(), want) {
		t.Errorf("前の期間: got %v, want %v", r.GetPrevious(), want)
	}
	days := r.GetDays()
	if len(days) != 10 || !proto.Equal(days[0], &analyticsv1.Day{Date: "2026-12-10", Orders: 1, SalesYen: 2700}) || !proto.Equal(days[5], &analyticsv1.Day{Date: "2026-12-15", RefundYen: 900}) ||
		!proto.Equal(days[9], &analyticsv1.Day{Date: "2026-12-19", Orders: 1, SalesYen: 500, RefundYen: 500}) {
		t.Errorf("got %v", days)
	}
	if p := r.GetProducts(); len(p) != 2 || !proto.Equal(p[0], &analyticsv1.ProductSales{ProductId: bowl, ProductName: "茶碗（新）", ShopId: "a", Units: 3, SalesYen: 2300}) || p[1].GetSalesYen() != 900 {
		t.Errorf("got %v", p)
	}

	m, err := staff.GetMallReport(t.Context(), connect.NewRequest(&analyticsv1.GetMallReportRequest{Period: &analyticsv1.Period{From: "2026-12-10", To: "2026-12-19"}}))
	if err != nil {
		t.Fatal(err)
	}
	if s := m.Msg.GetShops(); len(s) != 2 || s[0].GetShopId() != "b" || !proto.Equal(s[1], &analyticsv1.ShopSales{ShopId: "a", ShopName: "新しい名前", Orders: 2, SalesYen: 3200, RefundYen: 1400}) {
		t.Errorf("got %v", s)
	}
	if got := m.Msg.GetTotals(); got.GetSalesYen() != 12200 || got.GetBuyers() != 2 || got.GetRepeatBuyers() != 1 {
		t.Errorf("got %v", got)
	}

	for name, tc := range map[string]struct {
		c              analyticsv1connect.AnalyticsServiceClient
		shop, from, to string
		want           connect.Code
	}{
		"他の店舗":  {shop, "b", "2026-12-10", "2026-12-19", connect.CodePermissionDenied},
		"逆の期間":  {shop, "a", "2026-12-19", "2026-12-10", connect.CodeInvalidArgument},
		"長い期間":  {shop, "a", "2025-01-01", "2026-12-10", connect.CodeInvalidArgument},
		"日付でない": {shop, "a", "", "2026-12-10", connect.CodeInvalidArgument},
	} {
		if _, err := get(tc.c, tc.shop, tc.from, tc.to); connect.CodeOf(err) != tc.want {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := shop.GetMallReport(t.Context(), connect.NewRequest(&analyticsv1.GetMallReportRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("店舗が全体を見る: got %v", err)
	}
}

// TestCustomers は、12月10日から19日までのお客さまを、19日の時点で分ける。
func TestCustomers(t *testing.T) {
	app, url := testkit.Serve(t, db.Migrations(), setup)
	as := func(shops ...string) analyticsv1connect.AnalyticsServiceClient {
		return analyticsv1connect.NewAnalyticsServiceClient(http.DefaultClient, url, testkit.As(authn.Principal{Subject: "s", Kind: authn.KindSeller, ShopIDs: shops}))
	}
	publish, wait := publisher(t, app)
	bowl, plate := newID(), newID()
	buy := func(buyer, at, product string, yen int64) *orderv1.OrderConfirmed {
		o := order(buyer, &orderv1.SellerOrder{ShopId: "a", ShopName: "店", TotalYen: yen, Lines: []*orderv1.OrderLine{line(product, "品", 1, yen, 0)}})
		publish("", at, o)
		return o
	}
	buy("loyal", "2026-10-01T03:00:00Z", bowl, 100)
	buy("loyal", "2026-10-31T03:00:00Z", plate, 100) // 30日後
	buy("loyal", "2026-12-14T01:00:00Z", plate, 1000)
	buy("repeat", "2026-10-02T03:00:00Z", bowl, 100)
	buy("repeat", "2026-12-14T01:59:59Z", plate, 2000) // 73日後
	buy("new", "2026-12-19T14:59:59Z", plate, 4000)    // 日本時間の19日23時、土曜日
	buy("edge", "2026-09-20T03:00:00Z", bowl, 10)      // 90日前
	buy("cooling", "2026-09-19T03:00:00Z", bowl, 20)   // 91日前
	buy("lapsed", "2026-06-21T03:00:00Z", bowl, 30)    // 181日前
	canceled := buy("new", "2026-12-11T03:00:00Z", bowl, 8000)
	publish("a", "2026-12-12T03:00:00Z", &orderv1.SellerOrderCanceled{SellerOrderId: canceled.GetSellerOrders()[0].GetId()})
	buy("later", "2026-12-19T15:00:00Z", bowl, 9000)                                                                 // 期間の後
	publish("", "2026-09-01T03:00:00Z", order("new", &orderv1.SellerOrder{ShopId: "b", ShopName: "隣", TotalYen: 1})) // ほかの店舗での注文
	wait()

	get := func(c analyticsv1connect.AnalyticsServiceClient, shop string) (*analyticsv1.GetShopCustomersResponse, error) {
		r, err := c.GetShopCustomers(t.Context(), connect.NewRequest(&analyticsv1.GetShopCustomersRequest{ShopId: shop, Period: &analyticsv1.Period{From: "2026-12-10", To: "2026-12-19"}}))
		if err != nil {
			return nil, err
		}
		return r.Msg, nil
	}
	got, err := get(as("a"), "a")
	if err != nil {
		t.Fatal(err)
	}
	n := func(v int64) *int64 { return &v }
	month := func(m string, buyers int64, within ...*int64) *analyticsv1.FirstPurchaseMonth {
		within = append(within, nil, nil, nil)
		return &analyticsv1.FirstPurchaseMonth{Month: m, Buyers: buyers, Within_30Days: within[0], Within_90Days: within[1], Within_180Days: within[2]}
	}
	want := &analyticsv1.GetShopCustomersResponse{
		Sales:    &analyticsv1.CustomerSales{FirstOrders: 1, FirstSalesYen: 4000, RepeatOrders: 2, RepeatSalesYen: 3000, RepeatBuyers: 2},
		Previous: &analyticsv1.CustomerSales{},
		Segments: []*analyticsv1.SegmentSummary{
			{Segment: analyticsv1.CustomerSegment_CUSTOMER_SEGMENT_NEW, Buyers: 2, Orders: 2, SalesYen: 4010},
			{Segment: analyticsv1.CustomerSegment_CUSTOMER_SEGMENT_REPEAT, Buyers: 1, Orders: 2, SalesYen: 2100},
			{Segment: analyticsv1.CustomerSegment_CUSTOMER_SEGMENT_LOYAL, Buyers: 1, Orders: 3, SalesYen: 1200},
			{Segment: analyticsv1.CustomerSegment_CUSTOMER_SEGMENT_COOLING, Buyers: 1, Orders: 1, SalesYen: 20},
			{Segment: analyticsv1.CustomerSegment_CUSTOMER_SEGMENT_LAPSED, Buyers: 1, Orders: 1, SalesYen: 30},
		},
		Months: []*analyticsv1.FirstPurchaseMonth{
			month("2026-06", 1, n(0), n(0)), month("2026-07", 0, n(0), n(0)), month("2026-08", 0, n(0), n(0)), month("2026-09", 2, n(0)), month("2026-10", 2, n(1)), month("2026-11", 0), month("2026-12", 1),
		},
		MedianDaysToSecond: proto.Int32(30),
		FirstProducts:      []*analyticsv1.FirstProduct{{ProductId: bowl, ProductName: "品", Buyers: 5, ReturnedBuyers: 2}, {ProductId: plate, ProductName: "品", Buyers: 1}},
		Hours:              []*analyticsv1.HourOrders{{Weekday: 1, Hour: 10, Orders: 2}, {Weekday: 6, Hour: 23, Orders: 1}},
	}
	if !proto.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if empty, err := get(as("c"), "c"); err != nil || len(empty.GetSegments()) != 5 || empty.MedianDaysToSecond != nil || len(empty.GetMonths()) != 0 {
		t.Errorf("注文のない店舗: got %v, %v", empty, err)
	}
	if _, err := get(as("b"), "a"); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("他の店舗: got %v", err)
	}
}

// TestProductRanking は、12月10日から19日までの売れ筋を、その前の10日間と比べる。
func TestProductRanking(t *testing.T) {
	app, url := testkit.Serve(t, db.Migrations(), setup)
	as := func(p authn.Principal) analyticsv1connect.AnalyticsServiceClient {
		return analyticsv1connect.NewAnalyticsServiceClient(http.DefaultClient, url, testkit.As(p))
	}
	staff := as(authn.Principal{Subject: "o", Kind: authn.KindStaff})
	publish, wait := publisher(t, app)
	bowl, plate, vase, gone := newID(), newID(), newID(), newID()
	category := func(product, id string, revision int64) {
		publish("a", "2026-12-01T00:00:00Z", &catalogv1.ProductChanged{ProductId: product, Revision: revision, Content: &catalogv1.ProductContent{CategoryId: id}})
	}
	category(bowl, "tableware", 2)
	category(bowl, "old", 1) // 古い内容が後から届く
	category(plate, "tableware", 1)
	shop := func(id, name string, lines ...*orderv1.OrderLine) *orderv1.SellerOrder {
		return &orderv1.SellerOrder{ShopId: id, ShopName: name, Lines: lines}
	}
	publish("", "2026-11-29T03:00:00Z", order("m1", shop("a", "店", line(bowl, "茶碗", 9, 90000, 0)))) // 前の期間より前
	publish("", "2026-12-01T03:00:00Z", order("m1", shop("a", "店", line(bowl, "茶碗", 1, 5000, 0), line(gone, "箸", 1, 7000, 0))))
	publish("", "2026-12-10T03:00:00Z", order("m1", shop("a", "店", line(bowl, "茶碗", 2, 6100, 100), line(plate, "皿", 5, 2500, 0)), shop("b", "隣", line(vase, "壺", 1, 4000, 0))))
	publish("", "2026-12-19T03:00:00Z", order("m2", shop("a", "新しい店", line(plate, "皿（新）", 5, 2500, 0))))
	wait()

	list := func(req *analyticsv1.ListProductRankingRequest) *analyticsv1.ListProductRankingResponse {
		t.Helper()
		req.Period = &analyticsv1.Period{From: "2026-12-10", To: "2026-12-19"}
		r, err := staff.ListProductRanking(t.Context(), connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg
	}
	b := &analyticsv1.RankedProduct{Rank: 1, ProductId: bowl, ProductName: "茶碗", ShopId: "a", ShopName: "店", CategoryId: "tableware", Units: 2, SalesYen: 6000, Buyers: 1, PreviousUnits: 1, PreviousSalesYen: 5000}
	p := &analyticsv1.RankedProduct{Rank: 2, ProductId: plate, ProductName: "皿（新）", ShopId: "a", ShopName: "新しい店", CategoryId: "tableware", Units: 10, SalesYen: 5000, Buyers: 2}
	v := &analyticsv1.RankedProduct{Rank: 3, ProductId: vase, ProductName: "壺", ShopId: "b", ShopName: "隣", Units: 1, SalesYen: 4000, Buyers: 1}
	want := &analyticsv1.ListProductRankingResponse{Products: []*analyticsv1.RankedProduct{b, p, v}, Categories: []*analyticsv1.CategorySales{
		{CategoryId: "tableware", Products: 2, Units: 12, SalesYen: 11000, PreviousSalesYen: 5000}, {Products: 1, Units: 1, SalesYen: 4000, PreviousSalesYen: 7000},
	}}
	if got := list(&analyticsv1.ListProductRankingRequest{}); !proto.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	ids := func(r *analyticsv1.ListProductRankingResponse) string {
		names := map[string]string{bowl: "茶碗", plate: "皿", vase: "壺"}
		s := ""
		for _, p := range r.GetProducts() {
			s += names[p.GetProductId()]
		}
		return s
	}
	for want, req := range map[string]*analyticsv1.ListProductRankingRequest{
		"皿茶碗壺": {Sort: analyticsv1.ProductRankingSort_PRODUCT_RANKING_SORT_UNITS},
		"皿壺茶碗": {Sort: analyticsv1.ProductRankingSort_PRODUCT_RANKING_SORT_GROWTH},
		"茶碗皿":  {CategoryIds: []string{"tableware", "other"}},
		"":     {CategoryIds: []string{"other"}},
	} {
		if got := ids(list(req)); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	first := list(&analyticsv1.ListProductRankingRequest{PageSize: 2})
	if ids(first) != "茶碗皿" || first.GetNextPageToken() == "" {
		t.Errorf("最初のページ: got %v", first)
	}
	if second := list(&analyticsv1.ListProductRankingRequest{PageSize: 2, PageToken: first.GetNextPageToken()}); ids(second) != "壺" || second.GetProducts()[0].GetRank() != 3 || second.GetNextPageToken() != "" || len(second.GetCategories()) != 0 {
		t.Errorf("次のページ: got %v", second)
	}
	if _, err := staff.ListProductRanking(t.Context(), connect.NewRequest(&analyticsv1.ListProductRankingRequest{PageToken: "x"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("違う続きの場所: got %v", err)
	}
	seller := as(authn.Principal{Subject: "s", Kind: authn.KindSeller, ShopIDs: []string{"a"}})
	if _, err := seller.ListProductRanking(t.Context(), connect.NewRequest(&analyticsv1.ListProductRankingRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("店舗が見る: got %v", err)
	}
}
