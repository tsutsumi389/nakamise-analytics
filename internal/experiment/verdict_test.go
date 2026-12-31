package experiment

import (
	"math"
	"testing"

	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
)

// buys は、n 人のうち buyers 人が、1人 yen 円ずつ買った集計を返す。
func buys(n, buyers, yen int64) stats {
	return stats{Visitors: n, Buyers: buyers, Orders: buyers, SalesYen: buyers * yen, Squares: float64(buyers * yen * yen)}
}

func TestVerdict(t *testing.T) {
	for name, tc := range map[string]struct {
		a, b     stats
		percent  int32
		complete bool
		want     analyticsv1.ExperimentVerdict
	}{
		"Bがよい":     {buys(1000, 100, 1000), buys(1000, 140, 1000), 50, true, analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_B_BETTER},
		"Aがよい":     {buys(1000, 140, 1000), buys(1000, 100, 1000), 50, true, analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_A_BETTER},
		"差が分からない":  {buys(1000, 100, 1000), buys(1000, 120, 1000), 50, true, analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_NO_DIFFERENCE},
		"途中":       {buys(1000, 100, 1000), buys(1000, 140, 1000), 50, false, analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_IN_PROGRESS},
		"買った人が少ない": {buys(1000, 9, 1000), buys(1000, 40, 1000), 50, true, analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_TOO_FEW},
		"誰もいない":    {stats{}, stats{}, 50, true, analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_TOO_FEW},
		"割れ方が違う":   {buys(1000, 100, 1000), buys(1200, 170, 1000), 50, false, analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_UNEVEN},
		"決めた割合どおり": {buys(1800, 180, 1000), buys(200, 40, 1000), 10, true, analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_B_BETTER},
	} {
		if got := judge(tally{tc.a, tc.b}, tc.percent, tc.complete); got.GetVerdict() != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestDifference(t *testing.T) {
	near := func(got, want float64) bool { return math.Abs(got-want) < 0.0005*math.Max(1, math.Abs(want)) }
	r := judge(tally{buys(1000, 100, 1000), buys(1000, 140, 1000)}, 50, true)
	// 0.04 ± 1.96 × √(0.1×0.9/1000 + 0.14×0.86/1000)
	if d := r.GetBuyerRate(); !near(d.GetValue(), 0.04) || !near(d.GetLow(), 0.0116) || !near(d.GetHigh(), 0.0684) {
		t.Errorf("買った人の割合: got %v", d)
	}
	// 全員が同じ額を買うので、割合の差の1000倍になる（分散は n-1 で割る）
	if d := r.GetSalesPerVisitorYen(); !near(d.GetValue(), 40) || math.Abs(d.GetLow()-11.56) > 0.1 || math.Abs(d.GetHigh()-68.44) > 0.1 {
		t.Errorf("1人あたりの売上: got %v", d)
	}
}

// 写真のテストは、買った人が少なくても、開いた人の割合で判定する。
func TestImageVerdict(t *testing.T) {
	views := func(n, opened, buyers int64) stats { return stats{Visitors: n, Opened: opened, Buyers: buyers} }
	for name, tc := range map[string]struct {
		a, b stats
		want analyticsv1.ExperimentVerdict
	}{
		"Bが開かれた":    {views(1000, 100, 3), views(1000, 140, 2), analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_B_BETTER},
		"差が分からない":   {views(1000, 100, 10), views(1000, 120, 60), analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_NO_DIFFERENCE},
		"開いた人が少ない":  {views(1000, 9, 0), views(1000, 40, 0), analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_TOO_FEW},
		"人数の割れ方が違う": {views(1000, 100, 0), views(1300, 180, 0), analyticsv1.ExperimentVerdict_EXPERIMENT_VERDICT_UNEVEN},
	} {
		got := judgeImages(tally{tc.a, tc.b}, 50, true)
		if got.GetVerdict() != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
		if got.GetBuyerRate() != nil && tc.a.Buyers < minCell {
			t.Errorf("%s: 買った人が少ないのに差を出した: %v", name, got)
		}
	}
}
