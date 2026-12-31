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
	enough := t.A.enough() && t.B.enough()
	if enough {
		res.BuyerRate = difference(t.A.buyerRate, t.B.buyerRate)
		res.SalesPerVisitorYen = difference(t.A.salesPerVisitor, t.B.salesPerVisitor)
	}
	switch d := res.GetBuyerRate(); {
	case uneven(t, bPercent): // 途中でも、早く気づけるように知らせる
		res.Verdict = analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_UNEVEN
	case !complete:
		res.Verdict = analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_IN_PROGRESS
	case !enough:
		res.Verdict = analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_TOO_FEW
	case d.GetLow() > 0:
		res.Verdict = analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_B_BETTER
	case d.GetHigh() < 0:
		res.Verdict = analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_A_BETTER
	default:
		res.Verdict = analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_NO_DIFFERENCE
	}
	return res
}

func (s stats) enough() bool { return s.Buyers >= minCell && s.Visitors-s.Buyers >= minCell }

// buyerRate は、買った人の割合と、その平均の分散を返す。
func (s stats) buyerRate() (mean, variance float64) {
	n := float64(s.Visitors)
	mean = float64(s.Buyers) / n
	return mean, mean * (1 - mean) / n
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
