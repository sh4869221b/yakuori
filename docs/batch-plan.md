# Generic JSON の分割計画

`yakuori batch plan` は[Generic JSON v1](generic-json-v1.md) の未翻訳入力を先頭から検査し、全件が収まる場合に限り JSON の計画を標準出力に書きます。モデル、TM、配布先は開きません。計画には名前空間、ID、ハッシュが含まれるため非公開で保管してください。

```sh
CGO_ENABLED=0 go build -o ./yakuori ./cmd/yakuori
./yakuori batch plan --reserve-bytes 128 skills/yakuori-jp-localization/examples/source.json
```

## 境界と同一性

- 計画元だけに 262,144 bytes・4,096 units の上限を設けます。入力全体でIDが一意で、各unitは `translation` を持たず、原文980 bytes以下です。UTF-8境界、保護、タグ、参照などは既存の検査を使います。
- 各分割の入力と実際の出力には従来どおり1,495 bytes、76 units、原文合計1,036 bytes等の制限を適用します。原文を順に並べ、次の1件が収まらなくなる直前で区切ります。単一unitで収まらない場合も、全体の計画を破棄します。
- 見積もりは本番エンコーダーと同じコンパクトJSONです。空原文は空の訳文、非空原文は `"translation":""` の枠に加えてJSONエスケープ後の訳文用に1〜980 bytes（既定128）を確保します。予約は生成の制限でも、収まる保証でもありません。超過時は失敗として扱い、切り詰め・自動再試行は行いません。
- `yakuori.batch-plan/v1` は元ファイル全バイトのSHA-256と長さ、言語、scope、予約量を持ちます。各分割には1始まりの番号、コンパクト入力のSHA-256・長さ、原文合計、見積もり出力長、原順のIDと原文UTF-8のSHA-256を記録します。ダイジェストは小文字16進です。バッチを変えてもゲームとartifactの名前空間、ID、保護、話者・場面参照を変えません。元ファイルの空白変更も全体のハッシュを変えます。
- 実行側は元ファイルから計画を再生成し、各 `Batch.Input()` を既存Coreで処理します。`CheckOutput` は訳文欄の存在と入力メタデータの再照合用です。これだけで訳の受理やTM登録はできません。分割ごとに検証・stage検査・短いTM commit・安全公開が必要です。実出力超過時は当該分割をcommitしません。後続の失敗時にも既にcommitした行は残ります。すべてのIDと順序、再構築結果を検証するまで完成MODを公開しません。計画コマンドには進捗保存・実行・再開は含みません。

## 2026-12-19 の合成測定（#141）

Ryzen 7 9700X、Linux、Btrfs、Go 1.27.5、CGO無効、PLaMo 3 Translate 0.8B Q4_K_M（SHA-256 `70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6`）、CPU明示、英日、既定予約。`TestBatchSmoke` が番号付きの短い操作と4件ごとに長い禁止条件を組み立てます。各分割に通常の `localize` と同じ処理を1回実行し、同じ入力を同じTMで再実行します。表の入出力は各JSONの合計、本文はデコード後、tokenは実際の生成結果、時間は秒です。

| 件 | 元bytes | 分割 | 入力 / 出力bytes | 原文 / 訳文bytes | prompt / 生成token | 初回（読込） | 再利用 | 最大RSS KiB |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 1 | 209 | 1 | 209 / 251 | 12 / 25 | 23 / 4 | 0.683 (0.550) | 0.572 | 546932 |
| 64 | 3485 | 11 | 5145 / 7885 | 1335 / 1652 | 1607 / 423 | 13.716 (6.029) | 6.242 | 557220 |
| 256 | 13626 | 43 | 20598 / 31354 | 5524 / 6404 | 6612 / 1879 | 63.880 (26.056) | 27.561 | 558920 |

1・64件は別プロセス3回の時間中央値、256件はスナップショット先をtmpfsにして1回。RSSは登録を含めたプロセス最大値、時間は登録と計画を除き入出力と再検査を含みます。初回生成数は件数と一致し、再利用の生成は全群0件です。256件の再利用でもモデル読込に25.646秒かかりました。

4,096件（220,243 bytes）は計画だけを3回測定し、683分割、中央値6.677 ms、最大RSS 21,312 KiBでした。4,096件の推論と実ゲームは未実施です。合成4,096件を収容するため、計画元だけを次の2のべき乗の256 KiBまでとしました。訳文最長は68 bytesでした。既定予約128はこの合成例で余裕を持つための値です。長文・保護・エスケープの多いデータを保証しないため、Core側の上限は据え置きます。

```sh
export CGO_ENABLED=0
# TMPDIR は作業用の ext4 または Btrfs、モデルは許可済みのローカルファイル
export TMPDIR=/path/to/private-work
export YAKUORI_PLAMO_MODEL=/path/to/plamo.gguf
go test -count=1 -run '^TestBatch' ./internal/adapter/genericjson ./internal/cli
go test -c -tags batchsmoke -o "$TMPDIR/batch.test" ./internal/cli
for n in 1 64 4096; do
  for trial in 1 2 3; do
    "$TMPDIR/batch.test" -test.v -test.run "^TestBatchSmoke$/^$n$"
  done
done
YAKUORI_BATCH_CACHE=/path/to/private-tmpfs "$TMPDIR/batch.test" -test.v -test.run '^TestBatchSmoke$/^256$'
```
