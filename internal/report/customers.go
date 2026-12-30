package report

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgtype"
	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-analytics/internal/store"
)

const (
	firstMonths   = 12
	firstProducts = 10
)

// GetShopCustomers は、人数と額だけを返す。お客さまを見分けられる値は返さない。
func (h *Handler) GetShopCustomers(ctx context.Context, req *connect.Request[analyticsv1.GetShopCustomersRequest]) (*connect.Response[analyticsv1.GetShopCustomersResponse], error) {
	shop := req.Msg.GetShopId()
	if err := authn.RequireShop(ctx, shop); err != nil {
		return nil, err
	}
	res := &analyticsv1.GetShopCustomersResponse{}
	err := h.read(ctx, req.Msg.GetPeriod(), func(q *store.Queries, p period) (err error) {
		if res.Sales, err = customerSales(ctx, q, shop, p); err != nil {
			return err
		}
		if res.Previous, err = customerSales(ctx, q, shop, p.previous()); err != nil {
			return err
		}
		if res.Segments, err = segments(ctx, q, shop, p.last); err != nil {
			return err
		}
		if res.Months, err = months(ctx, q, shop, p.last); err != nil {
			return err
		}
		median, err := q.GetMedianDaysToSecond(ctx, store.GetMedianDaysToSecondParams{ShopID: shop, Last: p.last})
		if err != nil {
			return err
		}
		if median >= 0 {
			res.MedianDaysToSecond = &median
		}
		products, err := q.ListFirstProducts(ctx, store.ListFirstProductsParams{ShopID: shop, First: date(p.last.Time.AddDate(-1, 0, 1)), Last: p.last, MaxRows: firstProducts})
		if err != nil {
			return err
		}
		for _, r := range products {
			res.FirstProducts = append(res.FirstProducts, &analyticsv1.FirstProduct{ProductId: r.ProductID, ProductName: r.ProductName, Buyers: r.Buyers, ReturnedBuyers: r.ReturnedBuyers})
		}
		hours, err := q.ListHours(ctx, store.ListHoursParams{ShopID: shop, First: p.first, Last: p.last})
		for _, r := range hours {
			res.Hours = append(res.Hours, &analyticsv1.HourOrders{Weekday: r.Weekday, Hour: r.Hour, Orders: r.Orders})
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

func date(t time.Time) pgtype.Date { return pgtype.Date{Time: t, Valid: true} }

func customerSales(ctx context.Context, q *store.Queries, shop string, p period) (*analyticsv1.CustomerSales, error) {
	r, err := q.GetCustomerSales(ctx, store.GetCustomerSalesParams{ShopID: shop, First: p.first, Last: p.last})
	if err != nil {
		return nil, err
	}
	return &analyticsv1.CustomerSales{
		FirstOrders: r.FirstOrders, FirstSalesYen: r.FirstSalesYen, RepeatOrders: r.RepeatOrders, RepeatSalesYen: r.RepeatSalesYen, RepeatBuyers: r.RepeatBuyers,
	}, nil
}

// segments は、0人の層も含めて返す。
func segments(ctx context.Context, q *store.Queries, shop string, last pgtype.Date) ([]*analyticsv1.SegmentSummary, error) {
	rows, err := q.ListSegments(ctx, store.ListSegmentsParams{ShopID: shop, Last: last})
	if err != nil {
		return nil, err
	}
	var res []*analyticsv1.SegmentSummary
	for s := analyticsv1.CustomerSegment_CUSTOMER_SEGMENT_NEW; s <= analyticsv1.CustomerSegment_CUSTOMER_SEGMENT_LAPSED; s++ {
		res = append(res, &analyticsv1.SegmentSummary{Segment: s})
	}
	for _, r := range rows {
		s := res[r.Segment-1]
		s.Buyers, s.Orders, s.SalesYen = r.Buyers, r.Orders, r.SalesYen
	}
	return res, nil
}

// months は、最初のお客さまがいた月から last の月までを、0人の月も含めて返す。
func months(ctx context.Context, q *store.Queries, shop string, last pgtype.Date) ([]*analyticsv1.FirstPurchaseMonth, error) {
	end := time.Date(last.Time.Year(), last.Time.Month(), 1, 0, 0, 0, 0, time.UTC)
	rows, err := q.ListFirstPurchaseMonths(ctx, store.ListFirstPurchaseMonthsParams{ShopID: shop, First: date(end.AddDate(0, 1-firstMonths, 0)), Last: last})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var res []*analyticsv1.FirstPurchaseMonth
	for m := rows[0].Month.Time; !m.After(end); m = m.AddDate(0, 1, 0) {
		var r store.ListFirstPurchaseMonthsRow
		if len(rows) > 0 && rows[0].Month.Time.Equal(m) {
			r, rows = rows[0], rows[1:]
		}
		// 月の最後の日に買った人にも、同じ日数が過ぎてから数を出す。早く出すと、新しい月ほど少なく見える。
		after := func(days int, n int64) *int64 {
			if !m.AddDate(0, 1, days-1).Before(last.Time) {
				return nil
			}
			return &n
		}
		res = append(res, &analyticsv1.FirstPurchaseMonth{
			Month: m.Format("2006-01"), Buyers: r.Buyers, Within_30Days: after(30, r.Within30), Within_90Days: after(90, r.Within90), Within_180Days: after(180, r.Within180),
		})
	}
	return res, nil
}
