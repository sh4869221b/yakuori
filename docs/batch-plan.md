# Generic JSON の分割計画・実行・再開

`yakuori batch plan` は[Generic JSON v1](generic-json-v1.md) の未翻訳入力を先頭から検査し、全件が収まる場合に限り JSON の計画を標準出力に書きます。モデル、TM、配布先は開きません。計画には名前空間、ID、ハッシュが含まれるため非公開で保管してください。

```sh
CGO_ENABLED=0 go build -o ./yakuori ./cmd/yakuori
./yakuori batch plan --reserve-bytes 128 skills/yakuori-jp-localization/examples/source.json
```

[一括実行と中断復旧の検証結果](evidence/batch-147.md)にはCPU個別実行との比較、WebGPUでの合成4,096件、合成20件の意味評価も記載しています。

## 境界と同一性

- 計画元だけに 262,144 bytes・4,096 units の上限を設けます。入力全体でIDが一意で、各unitは `translation` を持たず、原文980 bytes以下です。UTF-8境界、保護、タグ、参照などは既存の検査を使います。
- 各分割の入力と実際の出力には従来どおり1,495 bytes、76 units、原文合計1,036 bytes等の制限を適用します。原文を順に並べ、次の1件が収まらなくなる直前で区切ります。単一unitで収まらない場合も、全体の計画を破棄します。
- 見積もりは本番エンコーダーと同じコンパクトJSONです。空原文は空の訳文、非空原文は `"translation":""` の枠に加えてJSONエスケープ後の訳文用に1〜980 bytes（既定128）を確保します。予約は生成の制限でも、収まる保証でもありません。超過時は失敗として扱い、切り詰め・自動再試行は行いません。
- `yakuori.batch-plan/v1` は元ファイル全バイトのSHA-256と長さ、言語、scope、予約量を持ちます。各分割には1始まりの番号、コンパクト入力のSHA-256・長さ、原文合計、見積もり出力長、原順のIDと原文UTF-8のSHA-256を記録します。ダイジェストは小文字16進です。バッチを変えてもゲームとartifactの名前空間、ID、保護、話者・場面参照を変えません。元ファイルの空白変更も全体のハッシュを変えます。
- 実行側は元ファイルから計画を再生成し、各 `Batch.Input()` を既存Coreで処理します。`CheckOutput` は訳文欄の存在と入力メタデータの再照合用です。これだけで訳の受理やTM登録はできません。分割ごとに検証・stage検査・短いTM commit・安全公開が必要です。実出力超過時は当該分割をcommitしません。後続の失敗時にも既にcommitした行は残ります。すべてのIDと順序、再構築結果を検証するまで完成MODを公開しません。計画コマンドには進捗保存・実行・再開は含みません。

## 実行と確認（#147）

`batch run` は選択済みのローカルモデルとTMを1回ずつ開き、1分割ずつ順番に処理します。言語と名前空間は元JSONで指定します。`--backend` は必須です。通常ビルドでは `cpu`、対応ビルドと機器では `cuda`、`webgpu`、`rocm` を指定できます。通信・モデル取得・生成再試行・backend変更は自動で行いません。

例では同梱の自作TSVを抽出し、2件を別々の分割にするため予約量を800 bytesにします。モデルを選択し、ext4かBtrfsにある非公開の作業先で実行してください。`YAKUORI` と `SKILL` はビルドした実行ファイルと同梱スキルの絶対パスに置き換えます。

```sh
set -eu
umask 077
YAKUORI=/path/to/yakuori
SKILL=/path/to/skills/yakuori-jp-localization
"$YAKUORI" doctor --check-model --backend cpu
python3 -B "$SKILL/scripts/demo.py" sample
"$YAKUORI" batch plan --reserve-bytes 800 sample/source.json > sample/plan.json
"$YAKUORI" batch run --backend cpu --reserve-bytes 800 --progress \
  --work-dir sample/work --output sample/all.json sample/source.json
"$YAKUORI" batch verify --backend cpu --reserve-bytes 800 \
  --work-dir sample/work --output sample/all.json sample/source.json
python3 -B "$SKILL/scripts/check_generic.py" compare-batch sample/source.json sample/all.json
python3 -B "$SKILL/scripts/demo.py" sample --translated sample/all.json
```

- `--work-dir` は新規ディレクトリ、`--output` はその外にある新規ファイルです。両方の親を用意し、シンボリックリンクを使わないでください。作業先には原文と訳文があります。ディレクトリは0700、ファイルは0600で作り、作業先と出力先を共有・編集しません。同じTMを別のコマンドが開いている間は競合で停止するため、順に実行します。
- 一括実行は未翻訳のGeneric JSON v1と任意の `--glossary FILE` に対応します。確定Context Pack・中立辞書の採否・外部レビュー済み訳の取り込みには、それぞれの入力に対して `localize` を使ってください。ゲームのバイナリは分割しません。
- `--progress` は各分割の成功後に件数だけを標準エラーに表示します。終了時は `batches=完了数/分割数` と状態を確認します。`verify` が終了コード0でも、途中までの記録が正常な場合があります。全件完了かつ `state=published` のときだけゲーム形式への再構築へ進めます。構造が正しくても意味や表示は別に評価します。

### 記録と再開

`manifest.jsonl` は `yakuori.batch-run/v1` のヘッダと追記イベントで構成します。元ファイルからその都度作り直す計画、モデルID・SHA-256、backend、実行プロファイルのダイジェスト、出力の絶対パスのSHA-256を固定します。プロファイルには有効な用語集を含みます。作業先は排他ロックし、1イベントごとに同期します。先頭はヘッダのSHA-256、各イベントは直前の小文字16進ハッシュとイベントのコンパクトJSONを連結したSHA-256で照合します。これは破損検出用です。編集された記録を信用して訳文を受け入れることはありません。記録上限は16 MiBです。

1. 中断後は同じモデル、backend、予約量、用語集、元ファイル、作業先、出力先で `batch verify` を実行します。モデルを読み込み、既存TMと成果物を照合します。生成、TM登録、イベント追記、公開は行いません。
2. `pending` は未着手の続き、`ready` は全件照合後の公開待ちです。出力が存在せず、記録が正常なら `verify` を `resume` に置き換えます。`done` の分割は生成し直しません。
3. `failed`・`canceled`・`interrupted` は原因を解消してから、表示された1始まりの番号を `resume` に指定します。たとえば2番で停止した場合は次のとおりです。番号なし・別番号は拒否します。再実行するのはその1分割だけで、成功すると未着手分へ進みます。

```sh
"$YAKUORI" batch resume --retry-failed 2 --backend cpu --reserve-bytes 800 \
  --work-dir sample/work --output sample/all.json sample/source.json
```

4. 各試行は独立した非公開ディレクトリに保存します。`running` で記録が途切れた場合は `interrupted` であり、その試行のTM保存有無は不明です。`failed`・`canceled` の `attempt_TMCommitted=true` は保存済みです。再開時は完全一致のTM候補でも現在の検証を通します。過去のstageを再公開しません。
5. 元ファイル、プロファイル、記録、完了済みの入力・出力、TMの齟齬は停止理由です。破損や復旧要求のある記録は保存します。途中の出力を寄せ集めたり、ログを切り詰めたりしません。上限超過で予約量を変える場合は新しい計画、作業先、出力先を使います。
6. 全分割の入力バイト・出力ダイジェストと内容、ID順・原文・保護・参照・言語・exact TMを照合します。元ファイル全体から新規に取り込んだ全件を再検証し、合計出力は1,495 bytes × 実分割数以下に制限します。閉じたstageを再度開いて照合し、新規作成専用のrenameで1ファイルを公開します。最終検査で失敗しても、先に確定した各分割のTMは残ります。
7. 最終renameから `published` 追記の間に停止した場合、`verify` は同じ内容でも公開未確認として失敗します。既存の出力を上書きせず、[公開記録](research/linux-publication.md)と照合してください。stage作成後に記録を残せなかった場合も既存の復旧ルールを適用します。

## 2026-12-19 の合成測定（#141）

Ryzen 7 9700X、Linux、Btrfs、Go 1.27.5、CGO無効、PLaMo 3 Translate 0.8B Q4_K_M（SHA-256 `70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6`）、CPU明示、英日、既定予約。`TestBatchSmoke` が番号付きの短い操作と4件ごとに長い禁止条件を組み立てます。各分割に通常の `localize` と同じ処理を1回実行し、同じ入力を同じTMで再実行します。表の入出力は各JSONの合計、本文はデコード後、tokenは実際の生成結果、時間は秒です。

| 件 | 元bytes | 分割 | 入力 / 出力bytes | 原文 / 訳文bytes | prompt / 生成token | 初回（読込） | 再利用 | 最大RSS KiB |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 1 | 209 | 1 | 209 / 251 | 12 / 25 | 23 / 4 | 0.683 (0.550) | 0.572 | 546932 |
| 64 | 3485 | 11 | 5145 / 7885 | 1335 / 1652 | 1607 / 423 | 13.716 (6.029) | 6.242 | 557220 |
| 256 | 13626 | 43 | 20598 / 31354 | 5524 / 6404 | 6612 / 1879 | 63.880 (26.056) | 27.561 | 558920 |

1・64件は別プロセス3回の時間中央値、256件はスナップショット先をtmpfsにして1回。RSSは登録を含めたプロセス最大値、時間は登録と計画を除き入出力と再検査を含みます。初回生成数は件数と一致し、再利用の生成は全群0件です。256件の再利用でもモデル読込に25.646秒かかりました。

4,096件（220,243 bytes）は計画だけを3回測定し、683分割、中央値6.677 ms、最大RSS 21,312 KiBでした。#141時点での4,096件の推論と実ゲームは未実施です。合成4,096件を収容するため、計画元だけを次の2のべき乗の256 KiBまでとしました。訳文最長は68 bytesでした。既定予約128はこの合成例で余裕を持つための値です。長文・保護・エスケープの多いデータを保証しないため、Core側の上限は据え置きます。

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
