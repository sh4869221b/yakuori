# 分割の実行・復旧と測定（#147）

2026-12-19、[分割契約](../batch-plan.md)の実装候補（ベース `6f904c296b6238a6198b1f314c7b9a3b45fcf04e`）。Ryzen 7 9700X、RX 9070 XT、Linux amd64、Btrfs、Go 1.27.5、CGO無効。PLaMo 3 Translate 0.8B Q4_K_M（`plamo3-08b`、GGUF版 `437115d67f543bcf630eac1cdc0735f8cdee4b2e`、SHA-256 `70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6`）。合成英日データのみ。実ゲームでの配布・表示、大規模な実MOD、CUDAの実機測定は未実施。

## モデルの読込回数と所要時間

`TestBatchSmoke` で #141 と同じ連番の開門指示と4件ごとの禁止条件を使用。予約は128 bytes。各行は独立プロセス3回、実行秒数は中央値、RSSは3回の最大値です。各プロセスの初回は空のTMで実行し、同じ入力とTMで出力先を変えて再利用を確認しました。入力の準備・モデル登録・事前の計画表示は計測外です。モデル読込は選択済みモデルを開く時間の合計で、各列の実行時間に含まれます。スナップショットはtmpfs、入出力はBtrfs、OSキャッシュは維持しました。

- CPUの個別実行は各分割をファイルに書き、`localize --format generic-json` で翻訳して個別に照合するまで。結合や再開記録は含みません。
- CPUとWebGPUの一括実行は `batch run` で計画を再計算し、各分割を保存して全体を照合し、結合JSONを公開するまで。コマンドごとにモデルを1回開きます。計測後にも全ID・原文順・訳文有無・再利用後の同一バイト列を照合しました。

| 経路 | 件 / 分割 | 出力bytes | 読込回数 | 初回（読込） | 再利用（読込） | 最大RSS KiB |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| CPU 個別 | 1 / 1 | 251 | 1 | 0.725 (0.576) | 0.614 (0.579) | 543064 |
| CPU 一括 | 1 / 1 | 251 | 1 | 0.757 (0.581) | 0.651 (0.581) | 541992 |
| CPU 個別 | 64 / 11 | 7885 | 11 | 14.022 (6.400) | 6.823 (6.420) | 553552 |
| CPU 一括 | 64 / 11 | 6225 | 1 | 8.072 (0.582) | 0.879 (0.583) | 574480 |
| CPU 個別 | 256 / 43 | 31354 | 43 | 58.216 (25.130) | 26.876 (25.053) | 561100 |
| CPU 一括 | 256 / 43 | 24382 | 1 | 32.673 (0.578) | 1.635 (0.585) | 577336 |
| WebGPU 一括 | 4096 / 683 | 401019 | 1 | 153.063 (0.691) | 17.170 (0.689) | 685528 |

CPUでは1件のときに一括処理の記録・再検証が負担になりました。64・256件ではモデルの再読込が減り、初回と再利用の両方で時間を短縮しました。個別の出力bytesは分割ファイルの合計です。ID順の `id`・`source`・`translation` を並べた配列のSHA-256は両経路の全試行で一致しました。256件で `b2088b032704353cac5a5d8557db7ff601d0cd46a93fe839f102fb1e54d79e71`。各サイズの初回の生成数は件数と一致し、再利用時はすべて0件です。

4,096件はRX 9070 XTの明示 `webgpu`（Vulkan、RADV）で実行しました。入力220,243 bytes、prompt 110,512 tokens、生成34,999 tokens。3回の初回所要時間は155.014、153.063、150.601秒。全6出力のSHA-256は `925dc5dca1f72dc83a886f6f05a644b65dad74de14f8537220428f6e230c100c`。RADVの非準拠警告がありました。CPUでの4,096件推論やWebGPUでの個別処理は比較していません。W3のGPU受入れは [#146の記録](acceptance/plamo-08b-webgpu-2026-12-19.md) に分けています。

```sh
set -eu
export CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=off
export TMPDIR=/path/to/private-btrfs
export YAKUORI_PLAMO_MODEL=/path/to/plamo.gguf
export YAKUORI_BATCH_CACHE=/path/to/private-tmpfs
go test -c -tags batchsmoke -o "$TMPDIR/smoke" ./internal/cli
for run in 0 1; do
  for n in 1 64 256; do
    for trial in 1 2 3; do
      YAKUORI_BATCH_RUN=$run "$TMPDIR/smoke" -test.v -test.run "^TestBatchSmoke$/^$n$"
    done
  done
done
export VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json
export YAKUORI_BATCH_RUN=1 YAKUORI_BATCH_FULL=1 YAKUORI_BATCH_BACKEND=webgpu
go test -c -tags gpu,batchsmoke -o "$TMPDIR/smoke-gpu" ./internal/cli
for trial in 1 2 3; do
  "$TMPDIR/smoke-gpu" -test.v -test.run '^TestBatchSmoke$/^4096$' -test.timeout=20m
done
```

## 失敗と再開

```sh
go test -count=1 -v -run '^Test(Batch|Manifest|ReserveCreate|Progress)' \
  ./internal/batch ./internal/adapter/genericjson ./internal/cli ./internal/publication
python3 -B -m unittest discover -s skills/yakuori-jp-localization/scripts
```

- [TSVデモ](../batch-plan.md) をCPUで実行。2分割、553 → 630 bytes。名前の置換記号と開始・終了タグ、話者・場面、IDの並びが保たれ、TSV再構築と再読込も成功しました。同じ検証用TMを別の実行が使用中に `verify` が一度 `tm_open` で停止し、競合解消後の再照合に成功しました。
- 自作の連番30件（`Open the gate near post N.`、Nは1〜30、IDは数字の文字列）を5分割し、2番の入力が作成された直後にテスト用CLIへSIGINTとSIGKILLを別々に送信しました。それぞれ `canceled`、`interrupted` で1/5、最終出力なし。`verify` は成功、番号なしと1番の再実行は拒否。`resume --retry-failed 2` で残りを完了し、再度 `verify` と `compare-batch` で30件を照合しました。1番はinode、更新時刻、出力バイト列が不変でした。
- 自動試験では分割の実出力超過、保護と用語の衝突、履歴破損、入力・モデル・TM・出力先の変更を拒否しました。2番でTM確定後に公開が競合した場合は既存ファイルを保全し、明示再開で再生成せずに2番を再検証しました。3分割の確定後に1番の出力を改変した場合は全体を公開せず、TMは3件とも維持しました。最終rename直後の完了記録欠落も未確認として停止しました。

## 指示文と用語の補助評価

構造検査を通った短い指示の一部に、動作を読み取りにくい訳がありました。Astra 6.3（`gpt-6.3-astra`、2026-12-19）が上記の合成例から桁数と境界例を含む20件を選び、同じ元JSONで4条件を比較しました。初見の一部の訳を知った上で、条件名を伏せて各IDの提示順を変え、原文と全80候補を直接読みました。判定を保存してから対応を戻し、集計しました。実MODは0件です。無作為抽出による精度推定、4,096件すべての評価、[#87](acceptance/astra-2026-12-19.md) の集計には使いません。

上記モデルとWebGPU、`batch run` と `batch verify` を使用。合成のIDは `gate-0001`〜`0004`、`0097`〜`0100`、`0385`〜`0388`、`0997`〜`1000`、`4093`〜`4096`。動作指示15件、禁止条件5件で、各群4分割です。原文・出力の構造検査は全群で成功しました。各ダイジェストはSHA-256の先頭16桁です。

| 推奨語（word） | 合格 | 不合格 | 保留 | 未評価 | profile | 出力 |
| --- | ---: | ---: | ---: | ---: | --- | --- |
| なし | 6 | 8 | 6 | 0 | `f0e7774c860ab253` | `04b6b596b1330965` |
| Open → 開ける | 20 | 0 | 0 | 0 | `4ee5e1abcd14b19f` | `244cedf4b3e0bf90` |
| Open → 開ける、gate → 門 | 20 | 0 | 0 | 0 | `df8b7d40b14e5168` | `8289167794853903` |
| Open gate → 門を開ける | 5 | 0 | 15 | 0 | `1aab64cc567970e1` | `b36a00b70613e696` |

- 操作の対象、指示と禁止、条件、数値、省略・追加、読みやすさを確認しました。門とゲートはどちらも可。全条件で5件の禁止、衛兵2人が戻るまでの条件と、20件の数字は保持されました。保護指定はありません。
- 指定なしの1〜3、97〜99、997、999は名称のような音写で、動作が不明瞭なため不合格。385〜387、4093〜4095は開門の後に付く番号の対象が曖昧で保留。998は番号が門に掛かり、UIの開放操作と判別できました。
- 動詞を個別に指定した2群では対象の門と動作を判別できました。句で指定した群では15件とも番号が述語の後に孤立したため保留です。3、99、385、998、4095、4096を逆順で再読し、24候補で判定の不一致は0件でした。機能確認用の限定例で、既定の用語集は変更していません。

新しい非公開ディレクトリで次のように入力を作れます。変数 `YAKUORI` と `SKILL` に `gpu` タグでビルドしたCLIと同梱スキルの絶対パスを設定し、同じ選択済みモデルで各条件に異なる作業先と出力先を指定します。元JSONのSHA-256は `c5c964c7d03967a7baf3175681a1ab9eda326a7ab911a14fd35cf01cacc3caca` です。

```sh
umask 077
python3 -B - <<'PY'
import json
from pathlib import Path

def save(path, doc):
    with Path(path).open("x", encoding="utf-8") as out:
        json.dump(doc, out, ensure_ascii=False, separators=(",", ":"))

def term(source, target):
    return dict(source=source, target=target, mode="prefer", match="word")

rows = []
for start in (1, 97, 385, 997, 4093):
    for n in range(start, start + 4):
        text = f"Open gate {n}." if n % 4 else f"Do not open gate {n} until both guards return."
        rows.append(dict(id=f"gate-{n:04d}", source=text))
save("source.json", dict(schema="yakuori.generic-json", version=1,
     scope=dict(game_namespace="sample", artifact_namespace="gate-check-147"),
     source_language="en", target_language="ja", units=rows))
save("verb.terms.json", [term("Open", "開ける")])
save("pairs.terms.json", [term("Open", "開ける"), term("gate", "門")])
save("phrase.terms.json", [term("Open gate", "門を開ける")])
PY
for group in base verb pairs phrase; do
  set --
  if [ "$group" != base ]; then
    set -- --glossary "$group.terms.json"
  fi
  for action in run verify; do
    "$YAKUORI" batch "$action" --backend webgpu --work-dir "$group" \
      --output "$group.json" "$@" source.json
  done
  python3 -B "$SKILL/scripts/check_generic.py" compare-batch source.json "$group.json"
done
```
