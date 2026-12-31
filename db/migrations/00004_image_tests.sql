-- +goose Up
-- 出店者が行う、商品の写真のA/Bテスト。catalog のイベントから写す。記録の仕方は、購入画面の実験と同じ
ALTER TABLE experiments
    -- NULL なら、購入画面の実験
    ADD COLUMN shop_id text,
    ADD COLUMN product_id uuid,
    ADD CHECK ((shop_id IS NULL) = (product_id IS NULL)),
    -- 写真のテストは、どちらも選ばずに終わることがある
    DROP CONSTRAINT experiments_check1,
    ADD CONSTRAINT experiments_finished CHECK (
        (finished_at IS NULL) = (result IS NULL) AND (adopted IS NULL OR finished_at IS NOT NULL)
        AND (product_id IS NOT NULL OR finished_at IS NULL OR adopted IS NOT NULL));
DROP INDEX experiments_unfinished;
CREATE UNIQUE INDEX experiments_unfinished ON experiments (target) WHERE finished_at IS NULL AND product_id IS NULL;

-- 写真のテストで、見た後に商品の画面を開いたか
ALTER TABLE experiment_visitors ADD COLUMN opened boolean NOT NULL DEFAULT false;

-- +goose Down
DELETE FROM experiment_visitors v USING experiments e WHERE e.id = v.experiment_id AND e.product_id IS NOT NULL;
DELETE FROM experiments WHERE product_id IS NOT NULL;
ALTER TABLE experiment_visitors DROP COLUMN opened;
DROP INDEX experiments_unfinished;
CREATE UNIQUE INDEX experiments_unfinished ON experiments (target) WHERE finished_at IS NULL;
ALTER TABLE experiments DROP CONSTRAINT experiments_finished,
    ADD CONSTRAINT experiments_check1 CHECK ((finished_at IS NULL) = (adopted IS NULL) AND (finished_at IS NULL) = (result IS NULL)),
    DROP COLUMN shop_id, DROP COLUMN product_id;
