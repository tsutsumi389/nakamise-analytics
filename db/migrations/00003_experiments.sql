-- +goose Up
-- 購入画面の見せ方を比べる実験（A/Bテスト）
CREATE TABLE experiments (
    id              uuid PRIMARY KEY,
    idempotency_key text NOT NULL UNIQUE,
    -- 比べる場所
    target          text NOT NULL,
    name            text NOT NULL,
    hypothesis      text NOT NULL,
    b_percent       integer NOT NULL CHECK (b_percent BETWEEN 1 AND 99),
    started_at      timestamptz NOT NULL,
    ends_at         timestamptz NOT NULL CHECK (ends_at > started_at),
    -- NULL なら、まだ終えていない
    finished_at     timestamptz,
    adopted         text CHECK (adopted IN ('a', 'b')),
    -- 終えたときの集計
    result          jsonb,
    CHECK ((finished_at IS NULL) = (adopted IS NULL) AND (finished_at IS NULL) = (result IS NULL))
);
-- 1つの場所で行う実験は、1つずつ
CREATE UNIQUE INDEX experiments_unfinished ON experiments (target) WHERE finished_at IS NULL;

-- 場所ごとの、いま全員に見せるほう。行がなければ、最初に決めたほうを見せる
CREATE TABLE experiment_defaults (
    target  text PRIMARY KEY,
    variant text NOT NULL CHECK (variant IN ('a', 'b'))
);

-- 実験中の画面を見たブラウザー。実験を終えると消す。visitor_id は実験ごとに違うので、ほかの実験とは結び付かない
CREATE TABLE experiment_visitors (
    experiment_id uuid NOT NULL REFERENCES experiments,
    visitor_id    uuid NOT NULL,
    variant       text NOT NULL CHECK (variant IN ('a', 'b')),
    carted        boolean NOT NULL DEFAULT false,
    PRIMARY KEY (experiment_id, visitor_id)
);

-- 見た後に行った注文。額は sales から取る
CREATE TABLE experiment_orders (
    experiment_id uuid NOT NULL,
    visitor_id    uuid NOT NULL,
    order_id      uuid NOT NULL,
    PRIMARY KEY (experiment_id, order_id),
    FOREIGN KEY (experiment_id, visitor_id) REFERENCES experiment_visitors ON DELETE CASCADE
);
CREATE INDEX experiment_orders_visitor ON experiment_orders (experiment_id, visitor_id);
CREATE INDEX sales_order ON sales (order_id);

-- +goose Down
DROP INDEX sales_order;
DROP TABLE experiment_orders, experiment_visitors, experiment_defaults, experiments;
