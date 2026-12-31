package experiment

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-analytics/internal/store"
)

var imageVariants = map[catalogv1.ImageVariant]string{
	catalogv1.ImageVariant_IMAGE_VARIANT_A: "a",
	catalogv1.ImageVariant_IMAGE_VARIANT_B: "b",
}

// SubscribeImageTests は、商品の写真のテストを写す。終わったら、集計を残してブラウザーごとの記録を消す。
// 終わりが始まりより先に届くと、記録のない終わったテストとして残し、後から届いた始まりでは変えない。
func SubscribeImageTests(s *event.Subscriber) {
	event.On(s, func(ctx context.Context, tx pgx.Tx, _ event.Meta, e *catalogv1.ImageTestChanged) error {
		q, t := store.New(tx), e.GetTest()
		if err := q.InsertImageTest(ctx, store.InsertImageTestParams{
			ID: t.GetId(), ShopID: t.GetShopId(), ProductID: t.GetProductId(), StartedAt: t.GetStartedAt().AsTime(), EndsAt: t.GetEndsAt().AsTime(),
		}); err != nil {
			return err
		}
		if t.GetFinishedAt() == nil {
			return nil
		}
		row, err := q.LockUnfinishedImageTest(ctx, store.LockUnfinishedImageTestParams{ID: t.GetId(), ShopID: t.GetShopId()})
		if errors.Is(err, pgx.ErrNoRows) { // もう終えてある
			return nil
		}
		if err != nil {
			return err
		}
		total, err := sumImages(ctx, q, row.ID)
		if err != nil {
			return err
		}
		result, err := json.Marshal(total)
		if err != nil {
			return err
		}
		adopted := imageVariants[t.GetAdopted()]
		if _, err := q.FinishExperiment(ctx, store.FinishExperimentParams{
			ID: row.ID, FinishedAt: pgtype.Timestamptz{Time: t.GetFinishedAt().AsTime(), Valid: true}, Adopted: pgtype.Text{String: adopted, Valid: adopted != ""}, Result: result,
		}); err != nil {
			return err
		}
		return q.DeleteExperimentVisitors(ctx, row.ID)
	})
}

func (h *Handler) GetImageTestResult(ctx context.Context, req *connect.Request[analyticsv1.GetImageTestResultRequest]) (*connect.Response[analyticsv1.GetImageTestResultResponse], error) {
	shop, id := req.Msg.GetShopId(), req.Msg.GetTestId()
	if err := authn.RequireShop(ctx, shop); err != nil {
		return nil, err
	}
	if !isUUID(id) {
		return nil, notFound(nil)
	}
	var res *analyticsv1.GetImageTestResultResponse
	// 終わると記録が消えるので、状態と集計を同じ時点で読む。
	err := pgx.BeginTxFunc(ctx, h.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := store.New(tx)
		e, err := q.GetImageTest(ctx, store.GetImageTestParams{ID: id, ShopID: shop})
		if err != nil {
			return notFound(err)
		}
		var t tally
		if e.FinishedAt.Valid {
			err = json.Unmarshal(e.Result, &t)
		} else {
			t, err = sumImages(ctx, q, e.ID)
		}
		res = judgeImages(t, e.BPercent, complete(e, time.Now()))
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

func sumImages(ctx context.Context, q *store.Queries, id string) (tally, error) {
	var t tally
	rows, err := q.SumImageTest(ctx, id)
	for _, r := range rows {
		s := stats{Visitors: r.Visitors, Opened: r.Opened, Carted: r.Carted, Buyers: r.Buyers, SalesYen: r.SalesYen}
		if r.Variant == "a" {
			t.A = s
		} else {
			t.B = s
		}
	}
	return t, err
}
