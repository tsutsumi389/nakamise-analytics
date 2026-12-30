package report

import (
	"context"
	"errors"
	"strconv"

	"connectrpc.com/connect"
	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-analytics/internal/store"
)

const (
	defaultPageSize = 50
	maxPageSize     = 100
	maxSkip         = 1_000_000
)

// ListProductRanking は、全店舗の商品を並べる。続きの場所は、それまでに返した件数で表す。
func (h *Handler) ListProductRanking(ctx context.Context, req *connect.Request[analyticsv1.ListProductRankingRequest]) (*connect.Response[analyticsv1.ListProductRankingResponse], error) {
	if err := authn.RequireKind(ctx, authn.KindStaff); err != nil {
		return nil, err
	}
	size := int(req.Msg.GetPageSize())
	if size <= 0 {
		size = defaultPageSize
	}
	size = min(size, maxPageSize)
	skip := 0
	if t := req.Msg.GetPageToken(); t != "" {
		n, err := strconv.Atoi(t)
		if err != nil || n < 0 || n > maxSkip {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("page_token が正しくありません"))
		}
		skip = n
	}
	sort := map[analyticsv1.ProductRankingSort]string{
		analyticsv1.ProductRankingSort_PRODUCT_RANKING_SORT_UNITS:  "units",
		analyticsv1.ProductRankingSort_PRODUCT_RANKING_SORT_GROWTH: "growth",
	}[req.Msg.GetSort()]
	categories := req.Msg.GetCategoryIds()
	if categories == nil {
		categories = []string{} // NULL にすると、1件も合わなくなる
	}
	res := &analyticsv1.ListProductRankingResponse{}
	err := h.read(ctx, req.Msg.GetPeriod(), func(q *store.Queries, p period) error {
		before := p.previous().first
		rows, err := q.ListProductRanking(ctx, store.ListProductRankingParams{
			Before: before, First: p.first, Last: p.last, CategoryIds: categories, Sort: sort, MaxRows: int32(size + 1), Skip: int32(skip),
		})
		if err != nil {
			return err
		}
		if len(rows) > size {
			rows = rows[:size]
			res.NextPageToken = strconv.Itoa(skip + size)
		}
		for i, r := range rows {
			res.Products = append(res.Products, &analyticsv1.RankedProduct{
				Rank: int64(skip + i + 1), ProductId: r.ProductID, ProductName: r.ProductName, ShopId: r.ShopID, ShopName: r.ShopName, CategoryId: r.CategoryID,
				Units: r.Units, SalesYen: r.SalesYen, Buyers: r.Buyers, PreviousUnits: r.PreviousUnits, PreviousSalesYen: r.PreviousSalesYen,
			})
		}
		if skip > 0 {
			return nil
		}
		list, err := q.ListCategorySales(ctx, store.ListCategorySalesParams{Before: before, First: p.first, Last: p.last})
		for _, r := range list {
			res.Categories = append(res.Categories, &analyticsv1.CategorySales{CategoryId: r.CategoryID, Products: r.Products, Units: r.Units, SalesYen: r.SalesYen, PreviousSalesYen: r.PreviousSalesYen})
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}
