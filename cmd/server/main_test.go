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
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/event"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"
	"google.golang.org/protobuf/proto"

	"github.com/tsutsumi389/nakamise-analytics/db"
)

func newID() string { return uuid.NewV7().String() }

// TestReport は、12月10日から19日までを、その前の10日間と比べる。
func TestReport(t *testing.T) {
	app, url := testkit.Serve(t, db.Migrations(), setup)
	as := func(p authn.Principal) analyticsv1connect.AnalyticsServiceClient {
		return analyticsv1connect.NewAnalyticsServiceClient(http.DefaultClient, url, testkit.As(p))
	}
	shop := as(authn.Principal{Subject: "s", Kind: authn.KindSeller, ShopIDs: []string{"a"}})
	staff := as(authn.Principal{Subject: "o", Kind: authn.KindStaff})
	sent := 0
	publish := func(shop, at string, m proto.Message) {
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
	bowl, plate := newID(), newID()
	line := func(id, name string, n, yen, off int64) *orderv1.OrderLine {
		return &orderv1.OrderLine{ProductId: id, ProductName: name, Quantity: n, AmountYen: yen, DiscountYen: off}
	}
	order := func(buyer string, list ...*orderv1.SellerOrder) *orderv1.OrderConfirmed {
		for _, so := range list {
			so.Id = newID()
		}
		return &orderv1.OrderConfirmed{OrderId: newID(), BuyerSubject: buyer, SellerOrders: list}
	}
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
	testkit.Eventually(t, "イベントの処理", func() bool {
		var n int
		return app.DB.QueryRow(t.Context(), `SELECT count(*) FROM kit.inbox`).Scan(&n) == nil && n == sent
	})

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
