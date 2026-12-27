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
