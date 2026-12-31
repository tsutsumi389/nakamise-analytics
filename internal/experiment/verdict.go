package experiment

import (
	"math"

	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
)

const (
	// 正規分布で、中央の95%が入る幅。
	z95 = 1.96
	// AとBの人数の割れ方が偶然に起こる確率が0.1%を下回る、カイ二乗の値（自由度1）。
	unevenChiSquare = 10.83
	// 割れ方を確かめるのに要る人数と、割合の差を正規分布で近づけるのに要る人数。
	minExpected, minCell = 5, 10
)

// stats は、片方の見せ方の集計。実験を終えると、この形でDBに残す。
type stats struct {
	Visitors int64 `json:"visitors"`
	// 商品の写真のテストだけで数える。
	Opened   int64 `json:"opened,omitempty"`
	Carted   int64 `json:"carted"`
	Buyers   int64 `json:"buyers"`
	Orders   int64 `json:"orders"`
	SalesYen int64 `json:"sales_yen"`
	// 1人ごとの売上の2乗の合計。
	Squares float64 `json:"squares"`
}

type tally struct {
	A stats `json:"a"`
	B stats `json:"b"`
}

// judge は、集計から差と判定を求める。complete は、決めた期間の最後まで続けたか。
func judge(t tally, bPercent int32, complete bool) *analyticsv1.ExperimentResult {
	res := &analyticsv1.ExperimentResult{A: toResult(t.A), B: toResult(t.B)}
	res.BuyerRate = rateDifference(t, buyers)
	if res.BuyerRate != nil {
		res.SalesPerVisitorYen = difference(t.A.salesPerVisitor, t.B.salesPerVisitor)
	}
	res.Verdict = verdict(t, bPercent, complete, res.BuyerRate)
	return res
}

// judgeImages は、写真のテストの差と判定を求める。1つの商品では買う人が少なく差が出にくいので、開いた人の割合で判定する。
func judgeImages(t tally, bPercent int32, complete bool) *analyticsv1.GetImageTestResultResponse {
	res := &analyticsv1.GetImageTestResultResponse{A: toImageResult(t.A), B: toImageResult(t.B), OpenRate: rateDifference(t, opened), BuyerRate: rateDifference(t, buyers)}
	res.Verdict = verdict(t, bPercent, complete, res.OpenRate)
	return res
}

// verdict は、割合の差から判定する。d が nil なら、人数が足りない。
func verdict(t tally, bPercent int32, complete bool, d *analyticsv1.Difference) analyticsv1.ExperimentVerdict {
	switch {
	case uneven(t, bPercent): // 途中でも、早く気づけるように知らせる
		return analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_UNEVEN
	case !complete:
		return analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_IN_PROGRESS
	case d == nil:
		return analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_TOO_FEW
	case d.GetLow() > 0:
		return analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_B_BETTER
	case d.GetHigh() < 0:
		return analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_A_BETTER
	default:
		return analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_NO_DIFFERENCE
	}
}

func buyers(s stats) int64 { return s.Buyers }
func opened(s stats) int64 { return s.Opened }

// rateDifference は、count に当たる人の割合の差を返す。当たる人か当たらない人が、どちらかで足りなければ nil。
func rateDifference(t tally, count func(stats) int64) *analyticsv1.Difference {
	for _, s := range []stats{t.A, t.B} {
		if count(s) < minCell || s.Visitors-count(s) < minCell {
			return nil
		}
	}
	rate := func(s stats) func() (mean, variance float64) {
		return func() (float64, float64) {
			n := float64(s.Visitors)
			mean := float64(count(s)) / n
			return mean, mean * (1 - mean) / n
		}
	}
	return difference(rate(t.A), rate(t.B))
}

// salesPerVisitor は、見た人1人あたりの売上と、その平均の分散を返す。買わなかった人は0円とする。
func (s stats) salesPerVisitor() (mean, variance float64) {
	n := float64(s.Visitors)
	mean = float64(s.SalesYen) / n
	return mean, max(0, s.Squares-n*mean*mean) / (n - 1) / n
}

func difference(a, b func() (mean, variance float64)) *analyticsv1.Difference {
	ma, va := a()
	mb, vb := b()
	d, w := mb-ma, z95*math.Sqrt(va+vb)
	return &analyticsv1.Difference{Value: d, Low: d - w, High: d + w}
}

// uneven は、人数の割れ方が、決めた割合から偶然では起こりにくいほど外れているかを返す。
func uneven(t tally, bPercent int32) bool {
	n := float64(t.A.Visitors + t.B.Visitors)
	b := n * float64(bPercent) / 100
	a := n - b
	if min(a, b) < minExpected {
		return false
	}
	da, db := float64(t.A.Visitors)-a, float64(t.B.Visitors)-b
	return da*da/a+db*db/b > unevenChiSquare
}

func toResult(s stats) *analyticsv1.VariantResult {
	return &analyticsv1.VariantResult{Visitors: s.Visitors, Carted: s.Carted, Buyers: s.Buyers, Orders: s.Orders, SalesYen: s.SalesYen}
}

func toImageResult(s stats) *analyticsv1.ImageVariantResult {
	return &analyticsv1.ImageVariantResult{Visitors: s.Visitors, Opened: s.Opened, Carted: s.Carted, Buyers: s.Buyers, SalesYen: s.SalesYen}
}
