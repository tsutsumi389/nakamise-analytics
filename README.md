# nakamise-analytics

売上とお客さまの動きを、店舗ごととモール全体で集計します。注文のイベントから写しを作るので、少し遅れて反映されます。

- 日ごとの売上、注文の数、取消と返品の額、売れている商品、買った人の数を返します。直前の同じ長さの期間と比べられます。
- 売上は、注文が成立した日に数えます。取消と返品は、起きた日に別の額として数え、売上からは引きません。
- 売上は、店舗の値引きを引き、送料を含む税込みの額です。モールが負担するクーポンとポイントは引きません。
- 日付は日本時間で区切ります。
- モール全体と店舗の順位は、運営スタッフだけが見られます。

会計の数字ではありません。締めと支払いは settlement、帳簿は accounting を使います。

## 開発

```sh
export TEST_DATABASE_URL=postgres://postgres:postgres@127.0.0.1:5432/postgres
make check     # 形式、静的検査、テスト
make generate  # db/ を変えたあと
```

## 起動に必要な環境変数

`DATABASE_URL`、`NATS_URL`、`AUTH_ISSUER`、`AUTH_JWKS_URL`、`AUTH_AUDIENCE`。`PORT` の既定は 8080 です。
手元での起動は [nakamise-platform](https://github.com/tsutsumi389/nakamise-platform) を使います。

## 決まり

- 店舗のデータを扱う操作は、最初に `authn.RequireShop` を呼びます。
- お客さまはIDだけで区別し、名前や住所を持ちません。
- 他のサービスのDBは読みません。APIかイベントを使います。
- `db/migrations` の適用済みのファイルは変えず、新しい番号で足します。

## まだないもの

- 商品の画面が見られた回数。購入画面での記録の同意の取り方を決めてから加えます。
