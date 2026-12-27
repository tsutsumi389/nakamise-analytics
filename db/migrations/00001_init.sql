-- +goose Up
-- 成立した店舗別注文
CREATE TABLE sales (
    seller_order_id   uuid PRIMARY KEY,
    order_id          uuid NOT NULL,
    shop_id           text NOT NULL,
    shop_name         text NOT NULL,
    -- お客さまのID。名前などは持たない
    buyer             text NOT NULL,
    sales_yen         bigint NOT NULL,
    mall_discount_yen bigint NOT NULL,
    units             bigint NOT NULL,
    -- 日本時間の日付
    sold_on           date NOT NULL,
    sold_at           timestamptz NOT NULL
);
CREATE INDEX sales_shop ON sales (shop_id, sold_on);
CREATE INDEX sales_day ON sales (sold_on);
CREATE INDEX sales_buyer ON sales (buyer, shop_id, sold_at);

CREATE TABLE sale_lines (
    seller_order_id uuid NOT NULL REFERENCES sales,
    product_id      uuid NOT NULL,
    product_name    text NOT NULL,
    units           bigint NOT NULL,
    sales_yen       bigint NOT NULL,
    PRIMARY KEY (seller_order_id, product_id)
);

-- 取消と返品。売上より先に届いてもよい
CREATE TABLE refunds (
    id          uuid PRIMARY KEY,
    shop_id     text NOT NULL,
    refund_yen  bigint NOT NULL,
    refunded_on date NOT NULL
);
CREATE INDEX refunds_shop ON refunds (shop_id, refunded_on);
CREATE INDEX refunds_day ON refunds (refunded_on);

-- +goose Down
DROP TABLE refunds, sale_lines, sales;
