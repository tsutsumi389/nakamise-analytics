package report

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-analytics/internal/store"
)

const (
	maxDays     = 366
	topProducts = 10
	topShops    = 20
)

// Handler は AnalyticsService の実装。
type Handler struct{ DB *pgxpool.Pool }

func (h *Handler) GetShopReport(ctx context.Context, req *connect.Request[analyticsv1.GetShopReportRequest]) (*connect.Response[analyticsv1.GetShopReportResponse], error) {
	if err := authn.RequireShop(ctx, req.Msg.GetShopId()); err != nil {
		return nil, err
	}
	res := &analyticsv1.GetShopReportResponse{}
	err := h.read(ctx, req.Msg.GetPeriod(), func(q *store.Queries, p period) (err error) {
		res.Totals, res.Previous, res.Days, res.Products, err = common(ctx, q, req.Msg.GetShopId(), p)
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) GetMallReport(ctx context.Context, req *connect.Request[analyticsv1.GetMallReportRequest]) (*connect.Response[analyticsv1.GetMallReportResponse], error) {
	if err := authn.RequireKind(ctx, authn.KindStaff); err != nil {
		return nil, err
	}
	res := &analyticsv1.GetMallReportResponse{}
	err := h.read(ctx, req.Msg.GetPeriod(), func(q *store.Queries, p period) (err error) {
		if res.Totals, res.Previous, res.Days, res.Products, err = common(ctx, q, "", p); err != nil {
			return err
		}
		shops, err := q.ListTopShops(ctx, store.ListTopShopsParams{First: p.first, Last: p.last, MaxRows: topShops})
		for _, s := range shops {
			res.Shops = append(res.Shops, &analyticsv1.ShopSales{ShopId: s.ShopID, ShopName: s.ShopName, Orders: s.Orders, SalesYen: s.SalesYen, RefundYen: s.RefundYen})
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

// period は、どちらの日も含む期間。
type period struct{ first, last pgtype.Date }

func parse(p *analyticsv1.Period) (period, error) {
	first, err1 := time.Parse(time.DateOnly, p.GetFrom())
	last, err2 := time.Parse(time.DateOnly, p.GetTo())
	if err1 != nil || err2 != nil || last.Before(first) || last.Sub(first) >= maxDays*24*time.Hour {
		return period{}, connect.NewError(connect.CodeInvalidArgument, errors.New("期間が正しくありません。1年以内で指定してください"))
	}
	return period{pgtype.Date{Time: first, Valid: true}, pgtype.Date{Time: last, Valid: true}}, nil
}

// previous は、すぐ前の同じ長さの期間を返す。
func (p period) previous() period {
	last := p.first.Time.AddDate(0, 0, -1)
	return period{pgtype.Date{Time: last.Add(-p.last.Time.Sub(p.first.Time)), Valid: true}, pgtype.Date{Time: last, Valid: true}}
}

// read は、1つの時点のデータから集計する。
func (h *Handler) read(ctx context.Context, m *analyticsv1.Period, fn func(*store.Queries, period) error) error {
	p, err := parse(m)
	if err != nil {
		return err
	}
	return pgx.BeginTxFunc(ctx, h.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return fn(store.New(tx), p)
	})
}

func common(ctx context.Context, q *store.Queries, shopID string, p period) (now, before *analyticsv1.Totals, days []*analyticsv1.Day, products []*analyticsv1.ProductSales, err error) {
	if now, err = totals(ctx, q, shopID, p); err != nil {
		return
	}
	if before, err = totals(ctx, q, shopID, p.previous()); err != nil {
		return
	}
	rows, err := q.ListDays(ctx, store.ListDaysParams{ShopID: shopID, First: p.first, Last: p.last})
	if err != nil {
		return
	}
	for _, r := range rows {
		days = append(days, &analyticsv1.Day{Date: r.Day.Time.Format(time.DateOnly), Orders: r.Orders, SalesYen: r.SalesYen, RefundYen: r.RefundYen})
	}
	top, err := q.ListTopProducts(ctx, store.ListTopProductsParams{ShopID: shopID, First: p.first, Last: p.last, MaxRows: topProducts})
	for _, r := range top {
		products = append(products, &analyticsv1.ProductSales{ProductId: r.ProductID, ProductName: r.ProductName, ShopId: r.ShopID, Units: r.Units, SalesYen: r.SalesYen})
	}
	return
}

func totals(ctx context.Context, q *store.Queries, shopID string, p period) (*analyticsv1.Totals, error) {
	r, err := q.GetTotals(ctx, store.GetTotalsParams{ShopID: shopID, First: p.first, Last: p.last})
	if err != nil {
		return nil, err
	}
	return &analyticsv1.Totals{
		Orders: r.Orders, Units: r.Units, SalesYen: r.SalesYen, RefundYen: r.RefundYen, Buyers: r.Buyers, RepeatBuyers: r.RepeatBuyers, MallDiscountYen: r.MallDiscountYen,
	}, nil
}
