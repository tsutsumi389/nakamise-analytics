-- +goose Up
-- 商品のいまのカテゴリ。catalog のイベントから写す。
CREATE TABLE products (
    id          uuid PRIMARY KEY,
    category_id text NOT NULL,
    -- 大きい番号が新しい
    revision    bigint NOT NULL
);

-- 取り消していない店舗別注文。nth は、その人がその店舗で買った何回目か、next_on は次に買った日。取消の refunds の id は、店舗別注文の id と同じ。
CREATE VIEW purchases AS
SELECT s.seller_order_id, s.shop_id, s.buyer, s.sales_yen, s.sold_on, s.sold_at,
    row_number() OVER w AS nth, lead(s.sold_on) OVER w AS next_on
FROM sales s WHERE NOT EXISTS (SELECT FROM refunds r WHERE r.id = s.seller_order_id)
WINDOW w AS (PARTITION BY s.shop_id, s.buyer ORDER BY s.sold_at, s.seller_order_id);

-- +goose Down
DROP VIEW purchases;
DROP TABLE products;
