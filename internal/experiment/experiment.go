// Package experiment は、購入画面の見せ方を2つに分けて比べる実験（A/Bテスト）を扱う。
// どちらを見せるかは購入画面が決め、ここは決まりと記録と結果を持つ。
package experiment

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	analyticsv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/analytics/v1"
	"github.com/tsutsumi389/nakamise-service-kit/audit"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/tsutsumi389/nakamise-analytics/internal/store"
)

const (
	roleAdmin = "admin"

	defaultPercent, minPercent, maxPercent = 50, 10, 90
	defaultDays, minDays, maxDays          = 14, 7, 60
	defaultPageSize, maxPageSize           = 50, 100
	maxVisits                              = 10
)

// targets は、比べられる場所。番号の順。first は、何も決めていないときに見せるほうで、購入画面の lib/experiment-rules.ts と揃える。
var targets = []struct {
	target analyticsv1.ExperimentTarget
	name   string // DBに入れる名前
	first  string
}{
	{analyticsv1.ExperimentTarget_EXPERIMENT_TARGET_SEARCH_PERSONALIZATION, "search_personalization", "b"},
	{analyticsv1.ExperimentTarget_EXPERIMENT_TARGET_HOME_SHELVES, "home_shelves", "a"},
	{analyticsv1.ExperimentTarget_EXPERIMENT_TARGET_CART_SUGGESTIONS, "cart_suggestions", "a"},
}

var variants = map[analyticsv1.ExperimentVariant]string{
	analyticsv1.ExperimentVariant_EXPERIMENT_VARIANT_A: "a",
	analyticsv1.ExperimentVariant_EXPERIMENT_VARIANT_B: "b",
}

func toVariant(s string) analyticsv1.ExperimentVariant {
	for v, name := range variants {
		if name == s {
			return v
		}
	}
	return analyticsv1.ExperimentVariant_EXPERIMENT_VARIANT_UNSPECIFIED
}

// nameOf は、場所のDBでの名前を返す。
func nameOf(t analyticsv1.ExperimentTarget) (string, error) {
	for _, d := range targets {
		if d.target == t {
			return d.name, nil
		}
	}
	return "", invalid("比べる場所を選んでください")
}

func invalid(msg string) error { return connect.NewError(connect.CodeInvalidArgument, errors.New(msg)) }
func refused(msg string) error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
}

func notFound(err error) error {
	if err == nil || errors.Is(err, pgx.ErrNoRows) {
		return connect.NewError(connect.CodeNotFound, errors.New("実験が見つかりません"))
	}
	return err
}

func isUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == 36
}

func lengthBetween(s string, lo, hi int) bool {
	n := utf8.RuneCountInString(s)
	return lo <= n && n <= hi
}

// Handler は ExperimentService の実装。
type Handler struct{ DB *pgxpool.Pool }

func (h *Handler) ListExperimentTargets(ctx context.Context, _ *connect.Request[analyticsv1.ListExperimentTargetsRequest]) (*connect.Response[analyticsv1.ListExperimentTargetsResponse], error) {
	if err := authn.RequireKind(ctx, authn.KindGuest, authn.KindMember, authn.KindStaff); err != nil {
		return nil, err
	}
	list, err := statuses(ctx, store.New(h.DB), time.Now())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&analyticsv1.ListExperimentTargetsResponse{Targets: list}), nil
}

func statuses(ctx context.Context, q *store.Queries, now time.Time) ([]*analyticsv1.ExperimentTargetStatus, error) {
	chosen, err := q.ListExperimentDefaults(ctx)
	if err != nil {
		return nil, err
	}
	open, err := q.ListUnfinishedExperiments(ctx)
	if err != nil {
		return nil, err
	}
	res := make([]*analyticsv1.ExperimentTargetStatus, len(targets))
	for i, d := range targets {
		s := &analyticsv1.ExperimentTargetStatus{Target: d.target, Current: toVariant(d.first)}
		for _, c := range chosen {
			if c.Target == d.name {
				s.Current = toVariant(c.Variant)
			}
		}
		for _, e := range open {
			if e.Target == d.name && e.EndsAt.After(now) {
				s.Running = &analyticsv1.RunningExperiment{ExperimentId: e.ID, BPercent: e.BPercent, EndsAt: timestamppb.New(e.EndsAt)}
			}
		}
		res[i] = s
	}
	return res, nil
}

func (h *Handler) RecordExperiment(ctx context.Context, req *connect.Request[analyticsv1.RecordExperimentRequest]) (*connect.Response[analyticsv1.RecordExperimentResponse], error) {
	// お客さまのトークンは、購入画面のサーバーだけが持つ。
	if err := authn.RequireKind(ctx, authn.KindGuest, authn.KindMember); err != nil {
		return nil, err
	}
	visits, event, order := req.Msg.GetVisits(), req.Msg.GetEvent(), req.Msg.GetOrderId()
	ordered := event == analyticsv1.ExperimentEvent_EXPERIMENT_EVENT_ORDERED
	switch {
	case len(visits) > maxVisits:
		return nil, invalid("一度に送れるのは10件までです")
	case ordered && !isUUID(order):
		return nil, invalid("order_id が正しくありません")
	case !ordered && order != "":
		return nil, invalid("order_id は、注文したときだけ入れます")
	}
	for _, v := range visits {
		if !isUUID(v.GetExperimentId()) || !isUUID(v.GetVisitorId()) || variants[v.GetVariant()] == "" {
			return nil, invalid("visits が正しくありません")
		}
	}
	err := postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		for _, v := range visits {
			var err error
			switch event {
			case analyticsv1.ExperimentEvent_EXPERIMENT_EVENT_SEEN:
				err = q.RecordExperimentVisitor(ctx, store.RecordExperimentVisitorParams{ExperimentID: v.GetExperimentId(), VisitorID: v.GetVisitorId(), Variant: variants[v.GetVariant()]})
			case analyticsv1.ExperimentEvent_EXPERIMENT_EVENT_CARTED:
				err = q.RecordExperimentCarted(ctx, store.RecordExperimentCartedParams{ExperimentID: v.GetExperimentId(), VisitorID: v.GetVisitorId()})
			case analyticsv1.ExperimentEvent_EXPERIMENT_EVENT_ORDERED:
				err = q.RecordExperimentOrder(ctx, store.RecordExperimentOrderParams{ExperimentID: v.GetExperimentId(), VisitorID: v.GetVisitorId(), OrderID: order})
			case analyticsv1.ExperimentEvent_EXPERIMENT_EVENT_OPENED:
				err = q.RecordExperimentOpened(ctx, store.RecordExperimentOpenedParams{ExperimentID: v.GetExperimentId(), VisitorID: v.GetVisitorId()})
			default:
				err = invalid("event が正しくありません")
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&analyticsv1.RecordExperimentResponse{}), nil
}

func (h *Handler) ListExperiments(ctx context.Context, req *connect.Request[analyticsv1.ListExperimentsRequest]) (*connect.Response[analyticsv1.ListExperimentsResponse], error) {
	if err := authn.RequireKind(ctx, authn.KindStaff); err != nil {
		return nil, err
	}
	before, size := req.Msg.GetPageToken(), int(req.Msg.GetPageSize())
	if before == "" {
		before = uuid.Max().String()
	} else if !isUUID(before) {
		return nil, invalid("page_token が正しくありません")
	}
	if size <= 0 {
		size = defaultPageSize
	}
	size = min(size, maxPageSize)
	rows, err := store.New(h.DB).ListExperiments(ctx, store.ListExperimentsParams{Before: before, MaxRows: int32(size + 1)})
	if err != nil {
		return nil, err
	}
	res := &analyticsv1.ListExperimentsResponse{}
	if len(rows) > size {
		rows = rows[:size]
		res.NextPageToken = rows[size-1].ID
	}
	now := time.Now()
	for _, e := range rows {
		res.Experiments = append(res.Experiments, toExperiment(e, now))
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) GetExperiment(ctx context.Context, req *connect.Request[analyticsv1.GetExperimentRequest]) (*connect.Response[analyticsv1.GetExperimentResponse], error) {
	if err := authn.RequireKind(ctx, authn.KindStaff); err != nil {
		return nil, err
	}
	if !isUUID(req.Msg.GetExperimentId()) {
		return nil, notFound(nil)
	}
	res := &analyticsv1.GetExperimentResponse{}
	// 終えると記録が消えるので、内容と集計を同じ時点で読む。
	err := pgx.BeginTxFunc(ctx, h.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := store.New(tx)
		e, err := q.GetExperiment(ctx, req.Msg.GetExperimentId())
		if err != nil {
			return notFound(err)
		}
		now := time.Now()
		var t tally
		if e.FinishedAt.Valid {
			err = json.Unmarshal(e.Result, &t)
		} else {
			t, err = sum(ctx, q, e.ID)
		}
		res.Experiment, res.Result = toExperiment(e, now), judge(t, e.BPercent, complete(e, now))
		return err
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) StartExperiment(ctx context.Context, req *connect.Request[analyticsv1.StartExperimentRequest]) (*connect.Response[analyticsv1.StartExperimentResponse], error) {
	if err := authn.RequireStaffRole(ctx, roleAdmin); err != nil {
		return nil, err
	}
	target, err := nameOf(req.Msg.GetTarget())
	if err != nil {
		return nil, err
	}
	name, hypothesis := strings.TrimSpace(req.Msg.GetName()), strings.TrimSpace(req.Msg.GetHypothesis())
	key, percent, days := req.Msg.GetIdempotencyKey(), req.Msg.GetBPercent(), req.Msg.GetDays()
	if percent == 0 {
		percent = defaultPercent
	}
	if days == 0 {
		days = defaultDays
	}
	switch {
	case !lengthBetween(name, 1, 60):
		return nil, invalid("名前は1から60文字です")
	case !lengthBetween(hypothesis, 0, 500):
		return nil, invalid("確かめたいことは500文字までです")
	case percent < minPercent || percent > maxPercent:
		return nil, invalid("Bを見せる割合は10から90です")
	case days < minDays || days > maxDays:
		return nil, invalid("期間は7日から60日です")
	case !lengthBetween(key, 1, 100):
		return nil, invalid("idempotency_key は1から100文字です")
	}
	now := time.Now()
	var e store.Experiment
	err = postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		n, err := q.InsertExperiment(ctx, store.InsertExperimentParams{
			ID: uuid.NewV7().String(), IdempotencyKey: key, Target: target, Name: name, Hypothesis: hypothesis,
			BPercent: percent, StartedAt: now, EndsAt: now.Add(time.Duration(days) * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		e, err = q.GetExperimentByKey(ctx, key)
		if errors.Is(err, pgx.ErrNoRows) {
			return refused("この場所では、ほかの実験を行っています。先にその実験を終えてください")
		}
		if err != nil || n == 0 { // 0 なら送り直し
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Action: "experiment.start", Target: e.ID, Detail: map[string]any{"target": target, "name": name, "b_percent": percent, "days": days}})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&analyticsv1.StartExperimentResponse{Experiment: toExperiment(e, now)}), nil
}

func (h *Handler) FinishExperiment(ctx context.Context, req *connect.Request[analyticsv1.FinishExperimentRequest]) (*connect.Response[analyticsv1.FinishExperimentResponse], error) {
	if err := authn.RequireStaffRole(ctx, roleAdmin); err != nil {
		return nil, err
	}
	adopt := variants[req.Msg.GetAdopt()]
	if adopt == "" {
		return nil, invalid("これから見せるほうを選んでください")
	}
	if !isUUID(req.Msg.GetExperimentId()) {
		return nil, notFound(nil)
	}
	res := &analyticsv1.FinishExperimentResponse{}
	err := postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		e, err := q.LockExperiment(ctx, req.Msg.GetExperimentId())
		if err != nil {
			return notFound(err)
		}
		if e.FinishedAt.Valid {
			return refused("この実験は、もう終えてあります")
		}
		t, err := sum(ctx, q, e.ID)
		if err != nil {
			return err
		}
		result, err := json.Marshal(t)
		if err != nil {
			return err
		}
		now := time.Now()
		if e, err = q.FinishExperiment(ctx, store.FinishExperimentParams{
			ID: e.ID, FinishedAt: pgtype.Timestamptz{Time: now, Valid: true}, Adopted: pgtype.Text{String: adopt, Valid: true}, Result: result,
		}); err != nil {
			return err
		}
		if err := q.DeleteExperimentVisitors(ctx, e.ID); err != nil {
			return err
		}
		if err := q.SaveExperimentDefault(ctx, store.SaveExperimentDefaultParams{Target: e.Target, Variant: adopt}); err != nil {
			return err
		}
		res.Experiment, res.Result = toExperiment(e, now), judge(t, e.BPercent, complete(e, now))
		return audit.Record(ctx, tx, audit.Entry{Action: "experiment.finish", Target: e.ID, Detail: map[string]any{"target": e.Target, "adopted": adopt, "result": t}})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ChooseVariant(ctx context.Context, req *connect.Request[analyticsv1.ChooseVariantRequest]) (*connect.Response[analyticsv1.ChooseVariantResponse], error) {
	if err := authn.RequireStaffRole(ctx, roleAdmin); err != nil {
		return nil, err
	}
	target, err := nameOf(req.Msg.GetTarget())
	if err != nil {
		return nil, err
	}
	variant := variants[req.Msg.GetVariant()]
	if variant == "" {
		return nil, invalid("見せるほうを選んでください")
	}
	res := &analyticsv1.ChooseVariantResponse{}
	err = postgres.InTx(ctx, h.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		open, err := q.ListUnfinishedExperiments(ctx)
		if err != nil {
			return err
		}
		for _, e := range open {
			if e.Target == target {
				return refused("この場所では実験を行っています。実験を終えるときに、見せるほうを選んでください")
			}
		}
		if err := q.SaveExperimentDefault(ctx, store.SaveExperimentDefaultParams{Target: target, Variant: variant}); err != nil {
			return err
		}
		list, err := statuses(ctx, q, time.Now())
		if err != nil {
			return err
		}
		for _, s := range list {
			if s.GetTarget() == req.Msg.GetTarget() {
				res.Target = s
			}
		}
		return audit.Record(ctx, tx, audit.Entry{Action: "experiment.choose", Target: target, Detail: map[string]any{"variant": variant}})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

func sum(ctx context.Context, q *store.Queries, id string) (tally, error) {
	var t tally
	rows, err := q.SumExperiment(ctx, id)
	for _, r := range rows {
		s := stats{Visitors: r.Visitors, Carted: r.Carted, Buyers: r.Buyers, Orders: r.Orders, SalesYen: r.SalesYen, Squares: r.Squares}
		if r.Variant == "a" {
			t.A = s
		} else {
			t.B = s
		}
	}
	return t, err
}

// complete は、決めた期間の最後まで続けたかを返す。途中で終えた実験は、終えた後も途中のまま。
func complete(e store.Experiment, now time.Time) bool {
	if e.FinishedAt.Valid {
		now = e.FinishedAt.Time
	}
	return !now.Before(e.EndsAt)
}

func toExperiment(e store.Experiment, now time.Time) *analyticsv1.Experiment {
	res := &analyticsv1.Experiment{
		Id: e.ID, Name: e.Name, Hypothesis: e.Hypothesis, BPercent: e.BPercent, State: analyticsv1.ExperimentState_EXPERIMENT_STATE_RUNNING,
		StartedAt: timestamppb.New(e.StartedAt), EndsAt: timestamppb.New(e.EndsAt), Adopted: toVariant(e.Adopted.String),
	}
	for _, d := range targets {
		if d.name == e.Target {
			res.Target = d.target
		}
	}
	switch {
	case e.FinishedAt.Valid:
		res.State, res.FinishedAt = analyticsv1.ExperimentState_EXPERIMENT_STATE_FINISHED, timestamppb.New(e.FinishedAt.Time)
	case complete(e, now):
		res.State = analyticsv1.ExperimentState_EXPERIMENT_STATE_AWAITING_DECISION
	}
	return res
}
