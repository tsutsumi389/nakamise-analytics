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
SELECT date_trunc('month', f.sold_on)::date AS month, count(*) AS buyers,
    count(*) FILTER (WHERE s.sold_on - f.sold_on <= 30) AS within_30,
    count(*) FILTER (WHERE s.sold_on - f.sold_on <= 90) AS within_90,
    count(*) FILTER (WHERE s.sold_on - f.sold_on <= 180) AS within_180
FROM purchases f LEFT JOIN purchases s ON s.shop_id = f.shop_id AND s.buyer = f.buyer AND s.nth = 2 AND s.sold_on <= sqlc.arg(last)::date
WHERE f.shop_id = $1 AND f.nth = 1 AND f.sold_on BETWEEN sqlc.arg(first)::date AND sqlc.arg(last)
GROUP BY month ORDER BY month;

-- 2回買った人がいなければ -1。
-- name: GetMedianDaysToSecond :one
SELECT coalesce(percentile_disc(0.5) WITHIN GROUP (ORDER BY s.sold_on - f.sold_on), -1)::int
FROM purchases f JOIN purchases s ON s.shop_id = f.shop_id AND s.buyer = f.buyer AND s.nth = 2
WHERE f.shop_id = $1 AND f.nth = 1 AND s.sold_on <= sqlc.arg(last)::date;

-- name: ListFirstProducts :many
SELECT l.product_id, (array_agg(l.product_name ORDER BY f.sold_at DESC))[1]::text AS product_name, count(*) AS buyers, count(s.buyer) AS returned_buyers
FROM purchases f JOIN sale_lines l ON l.seller_order_id = f.seller_order_id
LEFT JOIN purchases s ON s.shop_id = f.shop_id AND s.buyer = f.buyer AND s.nth = 2 AND s.sold_on <= sqlc.arg(last)::date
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
