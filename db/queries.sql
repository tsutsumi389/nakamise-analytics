-- 店舗の集計は shop_id で絞る。shop_id を空にして全体を見られるのは運営だけ。

-- name: InsertSale :exec
INSERT INTO sales (seller_order_id, order_id, shop_id, shop_name, buyer, sales_yen, mall_discount_yen, units, sold_on, sold_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: InsertSaleLine :exec
INSERT INTO sale_lines (seller_order_id, product_id, product_name, units, sales_yen) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (seller_order_id, product_id) DO UPDATE SET units = sale_lines.units + excluded.units, sales_yen = sale_lines.sales_yen + excluded.sales_yen;

-- name: InsertRefund :exec
INSERT INTO refunds (id, shop_id, refund_yen, refunded_on) VALUES ($1, $2, $3, $4);

-- 前にも買った人は、この期間より前に買ったか、この期間に2回以上注文した人。
-- name: GetTotals :one
WITH s AS (
    SELECT * FROM sales WHERE (sqlc.arg(shop_id)::text = '' OR shop_id = sqlc.arg(shop_id)) AND sold_on BETWEEN sqlc.arg(first)::date AND sqlc.arg(last)::date
), b AS (
    SELECT buyer, count(DISTINCT order_id) AS orders FROM s GROUP BY buyer
)
SELECT count(*) AS orders, coalesce(sum(s.units), 0)::bigint AS units, coalesce(sum(s.sales_yen), 0)::bigint AS sales_yen,
    coalesce(sum(s.mall_discount_yen), 0)::bigint AS mall_discount_yen,
    (SELECT count(*) FROM b) AS buyers,
    (SELECT count(*) FROM b WHERE b.orders > 1 OR EXISTS (
        SELECT FROM sales p WHERE p.buyer = b.buyer AND (sqlc.arg(shop_id) = '' OR p.shop_id = sqlc.arg(shop_id)) AND p.sold_on < sqlc.arg(first)
    )) AS repeat_buyers,
    (SELECT coalesce(sum(r.refund_yen), 0) FROM refunds r
        WHERE (sqlc.arg(shop_id) = '' OR r.shop_id = sqlc.arg(shop_id)) AND r.refunded_on BETWEEN sqlc.arg(first) AND sqlc.arg(last))::bigint AS refund_yen
FROM s;

-- name: ListDays :many
SELECT d.day::date AS day,
    coalesce((SELECT count(*) FROM sales s WHERE (sqlc.arg(shop_id)::text = '' OR s.shop_id = sqlc.arg(shop_id)) AND s.sold_on = d.day), 0)::bigint AS orders,
    coalesce((SELECT sum(s.sales_yen) FROM sales s WHERE (sqlc.arg(shop_id) = '' OR s.shop_id = sqlc.arg(shop_id)) AND s.sold_on = d.day), 0)::bigint AS sales_yen,
    coalesce((SELECT sum(r.refund_yen) FROM refunds r WHERE (sqlc.arg(shop_id) = '' OR r.shop_id = sqlc.arg(shop_id)) AND r.refunded_on = d.day), 0)::bigint AS refund_yen
FROM generate_series(sqlc.arg(first)::date, sqlc.arg(last)::date, interval '1 day') AS d(day) ORDER BY d.day;

-- 商品の名前は、一番新しい注文のものを使う。
-- name: ListTopProducts :many
SELECT l.product_id, (array_agg(l.product_name ORDER BY s.sold_at DESC))[1]::text AS product_name, min(s.shop_id)::text AS shop_id,
    sum(l.units)::bigint AS units, sum(l.sales_yen)::bigint AS sales_yen
FROM sales s JOIN sale_lines l ON l.seller_order_id = s.seller_order_id
WHERE (sqlc.arg(shop_id)::text = '' OR s.shop_id = sqlc.arg(shop_id)) AND s.sold_on BETWEEN sqlc.arg(first)::date AND sqlc.arg(last)::date
GROUP BY l.product_id ORDER BY sum(l.sales_yen) DESC, l.product_id LIMIT sqlc.arg(max_rows);

-- name: ListTopShops :many
SELECT s.shop_id, (array_agg(s.shop_name ORDER BY s.sold_at DESC))[1]::text AS shop_name, count(*) AS orders, sum(s.sales_yen)::bigint AS sales_yen,
    coalesce((SELECT sum(r.refund_yen) FROM refunds r WHERE r.shop_id = s.shop_id AND r.refunded_on BETWEEN sqlc.arg(first)::date AND sqlc.arg(last)::date), 0)::bigint AS refund_yen
FROM sales s WHERE s.sold_on BETWEEN sqlc.arg(first) AND sqlc.arg(last)
GROUP BY s.shop_id ORDER BY sum(s.sales_yen) DESC, s.shop_id LIMIT sqlc.arg(max_rows);

-- name: SaveProduct :exec
INSERT INTO products (id, category_id, revision) VALUES ($1, $2, $3)
ON CONFLICT (id) DO UPDATE SET category_id = excluded.category_id, revision = excluded.revision WHERE products.revision < excluded.revision;

-- name: GetCustomerSales :one
SELECT count(*) FILTER (WHERE nth = 1) AS first_orders, coalesce(sum(sales_yen) FILTER (WHERE nth = 1), 0)::bigint AS first_sales_yen,
    count(*) FILTER (WHERE nth > 1) AS repeat_orders, coalesce(sum(sales_yen) FILTER (WHERE nth > 1), 0)::bigint AS repeat_sales_yen,
    count(DISTINCT buyer) FILTER (WHERE nth > 1) AS repeat_buyers
FROM purchases WHERE shop_id = $1 AND sold_on BETWEEN sqlc.arg(first)::date AND sqlc.arg(last)::date;

-- 層の番号は、API の CustomerSegment と同じ。
-- name: ListSegments :many
WITH b AS (
    SELECT buyer, count(*) AS orders, sum(sales_yen) AS sales_yen, sqlc.arg(last)::date - max(sold_on) AS days_ago
    FROM purchases WHERE shop_id = $1 AND sold_on <= sqlc.arg(last) GROUP BY buyer
)
SELECT (CASE WHEN days_ago > 180 THEN 5 WHEN days_ago > 90 THEN 4 WHEN orders >= 3 THEN 3 WHEN orders = 2 THEN 2 ELSE 1 END)::int AS segment,
    count(*) AS buyers, sum(orders)::bigint AS orders, sum(sales_yen)::bigint AS sales_yen
FROM b GROUP BY segment ORDER BY segment;

-- name: ListFirstPurchaseMonths :many
SELECT date_trunc('month', sold_on)::date AS month, count(*) AS buyers,
    count(*) FILTER (WHERE next_on <= sqlc.arg(last)::date AND next_on - sold_on <= 30) AS within_30,
    count(*) FILTER (WHERE next_on <= sqlc.arg(last) AND next_on - sold_on <= 90) AS within_90,
    count(*) FILTER (WHERE next_on <= sqlc.arg(last) AND next_on - sold_on <= 180) AS within_180
FROM purchases WHERE shop_id = $1 AND nth = 1 AND sold_on BETWEEN sqlc.arg(first)::date AND sqlc.arg(last)
GROUP BY month ORDER BY month;

-- 2回買った人がいなければ -1。
-- name: GetMedianDaysToSecond :one
SELECT coalesce(percentile_disc(0.5) WITHIN GROUP (ORDER BY next_on - sold_on), -1)::int
FROM purchases WHERE shop_id = $1 AND nth = 1 AND next_on <= sqlc.arg(last)::date;

-- name: ListFirstProducts :many
SELECT l.product_id, (array_agg(l.product_name ORDER BY f.sold_at DESC))[1]::text AS product_name, count(*) AS buyers,
    count(*) FILTER (WHERE f.next_on <= sqlc.arg(last)::date) AS returned_buyers
FROM purchases f JOIN sale_lines l ON l.seller_order_id = f.seller_order_id
WHERE f.shop_id = $1 AND f.nth = 1 AND f.sold_on BETWEEN sqlc.arg(first)::date AND sqlc.arg(last)
GROUP BY l.product_id ORDER BY buyers DESC, returned_buyers DESC, l.product_id LIMIT sqlc.arg(max_rows);

-- name: ListHours :many
SELECT extract(isodow FROM sold_at AT TIME ZONE 'Asia/Tokyo')::int AS weekday, extract(hour FROM sold_at AT TIME ZONE 'Asia/Tokyo')::int AS hour, count(*) AS orders
FROM purchases WHERE shop_id = $1 AND sold_on BETWEEN sqlc.arg(first)::date AND sqlc.arg(last)::date
GROUP BY weekday, hour ORDER BY weekday, hour;

-- 全店舗の商品。運営だけが使う。before は、すぐ前の期間の最初の日。
-- name: ListProductRanking :many
WITH p AS (
    SELECT l.product_id, (array_agg(l.product_name ORDER BY s.sold_at DESC))[1]::text AS product_name,
        min(s.shop_id)::text AS shop_id, (array_agg(s.shop_name ORDER BY s.sold_at DESC))[1]::text AS shop_name,
        coalesce(sum(l.units) FILTER (WHERE s.sold_on >= sqlc.arg(first)::date), 0)::bigint AS units,
        coalesce(sum(l.sales_yen) FILTER (WHERE s.sold_on >= sqlc.arg(first)), 0)::bigint AS sales_yen,
        count(DISTINCT s.buyer) FILTER (WHERE s.sold_on >= sqlc.arg(first)) AS buyers,
        coalesce(sum(l.units) FILTER (WHERE s.sold_on < sqlc.arg(first)), 0)::bigint AS previous_units,
        coalesce(sum(l.sales_yen) FILTER (WHERE s.sold_on < sqlc.arg(first)), 0)::bigint AS previous_sales_yen
    FROM sales s JOIN sale_lines l ON l.seller_order_id = s.seller_order_id
    WHERE s.sold_on BETWEEN sqlc.arg(before)::date AND sqlc.arg(last)::date
    GROUP BY l.product_id
)
SELECT p.*, coalesce(c.category_id, '')::text AS category_id
FROM p LEFT JOIN products c ON c.id = p.product_id
WHERE p.units > 0 AND (cardinality(sqlc.arg(category_ids)::text[]) = 0 OR c.category_id = ANY(sqlc.arg(category_ids)))
ORDER BY (CASE sqlc.arg(sort)::text WHEN 'units' THEN p.units WHEN 'growth' THEN p.sales_yen - p.previous_sales_yen ELSE p.sales_yen END) DESC, p.sales_yen DESC, p.product_id
LIMIT sqlc.arg(max_rows) OFFSET sqlc.arg(skip);

-- name: ListCategorySales :many
SELECT coalesce(c.category_id, '')::text AS category_id,
    count(DISTINCT l.product_id) FILTER (WHERE s.sold_on >= sqlc.arg(first)::date) AS products,
    coalesce(sum(l.units) FILTER (WHERE s.sold_on >= sqlc.arg(first)), 0)::bigint AS units,
    coalesce(sum(l.sales_yen) FILTER (WHERE s.sold_on >= sqlc.arg(first)), 0)::bigint AS sales_yen,
    coalesce(sum(l.sales_yen) FILTER (WHERE s.sold_on < sqlc.arg(first)), 0)::bigint AS previous_sales_yen
FROM sales s JOIN sale_lines l ON l.seller_order_id = s.seller_order_id LEFT JOIN products c ON c.id = l.product_id
WHERE s.sold_on BETWEEN sqlc.arg(before)::date AND sqlc.arg(last)::date
GROUP BY coalesce(c.category_id, '') ORDER BY 4 DESC, 1;

-- ここから、実験（A/Bテスト）。

-- name: InsertExperiment :execrows
INSERT INTO experiments (id, idempotency_key, target, name, hypothesis, b_percent, started_at, ends_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT DO NOTHING;

-- name: GetExperimentByKey :one
SELECT * FROM experiments WHERE idempotency_key = $1 AND product_id IS NULL;

-- name: GetExperiment :one
SELECT * FROM experiments WHERE id = $1 AND product_id IS NULL;

-- name: LockExperiment :one
SELECT * FROM experiments WHERE id = $1 AND product_id IS NULL FOR UPDATE;

-- name: ListExperiments :many
SELECT * FROM experiments WHERE id < sqlc.arg(before) AND product_id IS NULL ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- 期間が過ぎて、判断を待つものも含む。
-- name: ListUnfinishedExperiments :many
SELECT * FROM experiments WHERE finished_at IS NULL AND product_id IS NULL;

-- name: FinishExperiment :one
UPDATE experiments SET finished_at = $2, adopted = $3, result = $4 WHERE id = $1 RETURNING *;

-- name: DeleteExperimentVisitors :exec
DELETE FROM experiment_visitors WHERE experiment_id = $1;

-- name: ListExperimentDefaults :many
SELECT * FROM experiment_defaults;

-- name: SaveExperimentDefault :exec
INSERT INTO experiment_defaults (target, variant) VALUES ($1, $2) ON CONFLICT (target) DO UPDATE SET variant = excluded.variant;

-- 実験の行を占有し、終えて消した後に加わらないようにする。
-- name: RecordExperimentVisitor :exec
INSERT INTO experiment_visitors (experiment_id, visitor_id, variant)
SELECT e.id, sqlc.arg(visitor_id)::uuid, sqlc.arg(variant)::text FROM experiments e
WHERE e.id = sqlc.arg(experiment_id) AND e.finished_at IS NULL AND e.ends_at > now() FOR SHARE OF e
ON CONFLICT DO NOTHING;

-- name: RecordExperimentCarted :exec
UPDATE experiment_visitors v SET carted = true FROM experiments e
WHERE v.experiment_id = sqlc.arg(experiment_id) AND v.visitor_id = sqlc.arg(visitor_id) AND NOT v.carted AND e.id = v.experiment_id AND e.ends_at > now();

-- name: RecordExperimentOpened :exec
UPDATE experiment_visitors v SET opened = true FROM experiments e
WHERE v.experiment_id = sqlc.arg(experiment_id) AND v.visitor_id = sqlc.arg(visitor_id) AND NOT v.opened AND e.id = v.experiment_id AND e.ends_at > now();

-- name: RecordExperimentOrder :exec
INSERT INTO experiment_orders (experiment_id, visitor_id, order_id)
SELECT v.experiment_id, v.visitor_id, sqlc.arg(order_id)::uuid FROM experiment_visitors v JOIN experiments e ON e.id = v.experiment_id
WHERE v.experiment_id = sqlc.arg(experiment_id) AND v.visitor_id = sqlc.arg(visitor_id) AND e.ends_at > now() FOR SHARE OF v
ON CONFLICT DO NOTHING;

-- 取り消した店舗別注文は、買わなかったものとして除く。squares は、1人あたりの売上のばらつきを求めるのに使う。
-- name: SumExperiment :many
WITH spent AS (
    SELECT o.visitor_id, count(DISTINCT s.order_id) AS orders, sum(s.sales_yen) AS yen
    FROM experiment_orders o JOIN sales s ON s.order_id = o.order_id
    WHERE o.experiment_id = $1 AND NOT EXISTS (SELECT FROM refunds r WHERE r.id = s.seller_order_id)
    GROUP BY o.visitor_id
)
SELECT v.variant, count(*) AS visitors, count(*) FILTER (WHERE v.carted) AS carted, count(p.visitor_id) AS buyers,
    coalesce(sum(p.orders), 0)::bigint AS orders, coalesce(sum(p.yen), 0)::bigint AS sales_yen, coalesce(sum(p.yen * p.yen), 0)::float8 AS squares
FROM experiment_visitors v LEFT JOIN spent p ON p.visitor_id = v.visitor_id
WHERE v.experiment_id = $1 GROUP BY v.variant;

-- ここから、商品の写真のA/Bテスト。

-- name: InsertImageTest :exec
INSERT INTO experiments (id, idempotency_key, target, name, hypothesis, b_percent, started_at, ends_at, shop_id, product_id)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(id)::uuid::text, 'product_image', '', '', 50, sqlc.arg(started_at), sqlc.arg(ends_at), sqlc.arg(shop_id)::text, sqlc.arg(product_id)::uuid)
ON CONFLICT DO NOTHING;

-- name: GetImageTest :one
SELECT * FROM experiments WHERE id = sqlc.arg(id) AND shop_id = sqlc.arg(shop_id)::text;

-- name: LockUnfinishedImageTest :one
SELECT * FROM experiments WHERE id = sqlc.arg(id) AND shop_id = sqlc.arg(shop_id)::text AND finished_at IS NULL FOR UPDATE;

-- 数えるのは、その商品の分だけ。ほかの商品だけを買った人は、買わなかった人とする。
-- name: SumImageTest :many
WITH spent AS (
    SELECT o.visitor_id, sum(l.sales_yen) AS yen
    FROM experiment_orders o JOIN experiments e ON e.id = o.experiment_id
    JOIN sales s ON s.order_id = o.order_id JOIN sale_lines l ON l.seller_order_id = s.seller_order_id AND l.product_id = e.product_id
    WHERE o.experiment_id = $1 AND NOT EXISTS (SELECT FROM refunds r WHERE r.id = s.seller_order_id)
    GROUP BY o.visitor_id
)
SELECT v.variant, count(*) AS visitors, count(*) FILTER (WHERE v.opened) AS opened, count(*) FILTER (WHERE v.carted) AS carted,
    count(p.visitor_id) AS buyers, coalesce(sum(p.yen), 0)::bigint AS sales_yen
FROM experiment_visitors v LEFT JOIN spent p ON p.visitor_id = v.visitor_id
WHERE v.experiment_id = $1 GROUP BY v.variant;
