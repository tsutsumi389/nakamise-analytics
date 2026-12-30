// Package report は、注文のイベントから売上を集計する。
package report

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-analytics/internal/store"
)

// japan は、日ごとの集計に使う時刻の基準。
var japan = time.FixedZone("JST", 9*60*60)

// day は、日本時間の日付を返す。
func day(t time.Time) pgtype.Date {
	y, m, d := t.In(japan).Date()
	return pgtype.Date{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC), Valid: true}
}

// Subscribe は、注文の成立、取消、返品を写すイベントを登録する。
func Subscribe(s *event.Subscriber) {
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *orderv1.OrderConfirmed) error {
		q := store.New(tx)
		for _, so := range e.GetSellerOrders() {
			p := store.InsertSaleParams{
				SellerOrderID: so.GetId(), OrderID: e.GetOrderId(), ShopID: so.GetShopId(), ShopName: so.GetShopName(), Buyer: e.GetBuyerSubject(),
				SalesYen: so.GetTotalYen(), MallDiscountYen: so.GetMallDiscountYen() + so.GetPoints(), SoldOn: day(m.OccurredAt), SoldAt: m.OccurredAt,
			}
			for _, l := range so.GetLines() {
				p.Units += l.GetQuantity()
			}
			if err := q.InsertSale(ctx, p); err != nil {
				return err
			}
			for _, l := range so.GetLines() {
				if err := q.InsertSaleLine(ctx, store.InsertSaleLineParams{
					SellerOrderID: so.GetId(), ProductID: l.GetProductId(), ProductName: l.GetProductName(), Units: l.GetQuantity(), SalesYen: l.GetAmountYen() - l.GetDiscountYen(),
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *orderv1.SellerOrderCanceled) error {
		// 0円でも残す。取り消した注文を、お客さまの集計から除くのに使う。
		return refund(ctx, tx, m, e.GetSellerOrderId(), e.GetRefundYen()+e.GetPoints()+e.GetMallDiscountYen())
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *orderv1.ReturnCompleted) error {
		yen := e.GetRefundYen() + e.GetPoints() + e.GetMallDiscountYen()
		if yen == 0 { // 返品を受け入れなかった
			return nil
		}
		return refund(ctx, tx, m, e.GetReturnId(), yen)
	})
}

// SubscribeProducts は、商品のカテゴリを写すイベントを登録する。
// 売上とは別の受信にする。同じ受信に後から種類を足すと、それより前に出たイベントが届かないため。
func SubscribeProducts(s *event.Subscriber) {
	event.On(s, func(ctx context.Context, tx pgx.Tx, _ event.Meta, e *catalogv1.ProductChanged) error {
		return store.New(tx).SaveProduct(ctx, store.SaveProductParams{ID: e.GetProductId(), CategoryID: e.GetContent().GetCategoryId(), Revision: e.GetRevision()})
	})
}

func refund(ctx context.Context, tx pgx.Tx, m event.Meta, id string, yen int64) error {
	return store.New(tx).InsertRefund(ctx, store.InsertRefundParams{ID: id, ShopID: m.ShopID, RefundYen: yen, RefundedOn: day(m.OccurredAt)})
}
