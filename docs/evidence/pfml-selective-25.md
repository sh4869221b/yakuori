# PLaMo 3 Translate で選択的文脈を比較する（#25）

**自動適用するカテゴリはない。** 直前の台詞だけが、合成6件の意味と費用の基準を通過した。次は許諾を確認した会話でこのカテゴリを再検証する。話者と場面は保留。通常ビルドの文脈なし翻訳を維持し、調査用 `pfmlcontext` でも明示的な指定と確定済みの Context Pack を必要とする。

2026-12-19、[main 5cb809d2](https://github.com/sh4869221b/yakuori/commit/5cb809d26cb80394a3bccb63f66863848f6d7590) の推論・CLIに試験を追加して実行した。評価者は Astra 6.3（`gpt-6.3-astra`）、記録は `pfml-selective-v1`。全件この調査用の合成例で、実MODは0件。過去の [Index比較](selective-context-25.md) の人手判定欄と #87 の評価記録は変更しない。今回はAIによる意味判定であり、人手票は作成していない。

## 判定基準 v1

合成の英日9原文に対する18通りの参照を試す。各カテゴリ3対6件。試行前に次を固定した。ゲームの出現率や製品の性能保証を示すものではない。

- 公式の場と親しい相手の敬体・常体、待つ時間、痛む場合の静止、封印と蝋封、港と通信ポート、指輪と競技リング、バットとコウモリ、ネズミとマウス、送風機と支持者を区別する。各行の原文と**同じ参照**を両訳の判定に使う。Aはその情報なしで生成した場合の結果。動作・主体・対象・時制、追加や省略、否定・条件・数値、用語、読みやすさ、資料の混入を確認する。タグや置換記号は別のCLI試験で扱う。
- 原文の意味と参照に合い自然なら可、誤訳・欠落・混入・明確な口調違いは不可、文脈を区別できない境界例は保留。判定時にA/Bを隠し、順序を混ぜる。境界例は左右を逆転して再読し、不一致は保留とする。同じ訳は同じ文脈下で同じ判定。反復回数は訳の件数に含めない。
- 旧基準に沿い、カテゴリごとにBで全対の両方に対応し、Aより良い例があり、悪化・混入・保留がないことを求める。費用は短文の選択利用を想定し、各件の入力増加が32トークン以内、カテゴリ内の対応する生成時間差の中央値が10 ms以内、95パーセンタイルが20 ms以内を今回の目安にした。10 msは先行調査 #145の場面追加費用（約4–8 ms）を少し超える幅、32は短い1項目の上限目安。どれかを満たさなければ自動適用は見送る。通過しても実ゲームでの独立検証に進める候補まで。

## 条件と観測

- [原文・参照のTSV](../../internal/inference/native/testdata/pfml-selective-v1.tsv) の順は ID、原文、参照。SHA-256 は `655f588974eff667afd7498d340a731f378a5135e0335d1c2360a52837a7102c`。旧比較の3対を含め、前後の台詞については現行の Resolver が扱える**明示された直前1件の原文**に限定した。次の台詞、複数行、全体設定、複数カテゴリの効果は未評価。
- [#145 のモデルと公式テンプレート](pfml-context-145.md)を固定。`plamo3-08b` は PLaMo 3 Translate 0.8B Q4_K_M、GGUF revision `437115d67f543bcf630eac1cdc0735f8cdee4b2e`、573,126,848 bytes、SHA-256 `70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6`。テンプレートは `ad7eb87b161c6792be070d777a9f9da50c9e57a77e1fa5cca3a24b91b6bdb9e9`。
- メインPCの Ryzen 7 9700X、Radeon RX 9070 XT、Linux amd64、RADV GFX1201、Mesa 26.3.2-arch3.2、Go 1.27.5、CGO無効。`webgpu` の実行経路は `vulkan-resident`、実効 `q4k`、KV f32、4096 tokens。RADV は非適合の試験用警告を出した。CPUへの切替なし。ROCmやCPUへ結果を外挿しない。
- 原文、en→ja、生成 policy v1（greedy、seed 0、上限128、30秒、停止ID 1 / 16）を一致させた。Aは `plamo3-translation`、Bは `plamo3-translation-resolved-context-v1`。Bだけ `Speaker: ` と説明、`Scene: ` と要約、`Previous line: ` と直前の原文のいずれか1件をPFMLの参照欄に入れた。日本語の正解や辞書は渡していない。
- [実機テスト](../../internal/inference/native/pfml_selective_gpu_test.go)は1回ロードし別文で1回ウォームアップ後、先頭行を毎周1件進め、各行ABとBAを6回ずつ計12周。毎回位置0から生成。全432回がStopで、入力は `CountTokens`、実token ID数、`Generate.PromptTokens` が一致し、各条件の出力と出力token数は全周同じだった。`Generate` だけを計時し、準備・カウント・モデルロード・TM・分割・公開・採点を含めない。
- [各条件の生データ](../../internal/inference/native/testdata/pfml-selective-v1.jsonl) はTSVと同じ順のA、B各1行。SHA-256 は `756d23ece0654778a9a870b64479d5ee867331ff34c13c3ba6259f23205114f7`。`Selection` は選択の正規形、`Prompt` は実際に描画した全文のSHA-256。`Input` と `Output` は入力のtoken数と、停止IDを除いた出力のtoken数、`Microseconds` は周順の生成時間。モデル不要の[照合試験](../../internal/inference/native/pfml_selective_test.go)は選択と描画の再構成、ID、条件、件数を検査する。意味の判定にこの検査を使わない。

### 費用と採否

token数は各行を1回ずつ合計。時間は各群72回、差は同じ周・同じ行の72組のB−A。中央値は中央2点の平均、p95は昇順で69番目。表示はms。短文のため数msでも相対負担は大きい。

| カテゴリ | A 入 / 出 → B 入 / 出 | 入力増 / 件 | A 中央 / p95 | B 中央 / p95 | 差 中央 / p95 | A → B 可・否・保留 | 採否 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 話者 | 150 / 26 → 259 / 28 | 16–21 | 16.784 / 28.822 | 21.685 / 37.255 | 6.066 / 10.583 | 3・2・1 → 4・1・1 | 保留。患者への敬体は改善したが親しい相手を区別できない。 |
| 場面 | 152 / 42 → 264 / 41 | 15–22 | 15.4645 / 29.670 | 21.691 / 35.412 | 5.865 / 8.030 | 3・3・0 → 5・0・1 | 保留。蝋封と通信ポートは改善、競技設備の撤去指示に曖昧さが残る。 |
| 直前 | 152 / 34 → 243 / 40 | 13–17 | 19.4885 / 21.350 | 25.5145 / 26.655 | 5.885 / 13.780 | 3・3・0 → 6・0・0 | 次の比較へ。動物、周辺機器、送風機で改善し、対の3件にも対応した。 |

試験の共通処理を整理した後に全432回を再実行した。36条件で選択・描画・入出力token数・訳文が初回と一致した。対応差の中央値 / p95は順に 6.0255 / 10.337、6.0345 / 7.600、5.789 / 13.565 ms。採否は変わらない。計測前の事前検査で要求値の `int4` と実効値の `q4k` を取り違えた試行は開始せず、検査を修正してから測定した。

### 原文と訳文を読んだ結果

「提示」は初読の順番と開示後の左右。再読では全18件の左右を反転し、行順も変えた。2回の判定の不一致は0件。同一評価者が同じ文を再読しており、独立した二者の合意ではない。同一訳や既知の例から条件を推測できる余地がある。「保」は判定保留、未読は0件。両群とも参照にしかない情報や台詞の混入は見つからず、数値、否定、条件の重大な欠落・反転も見つからなかった。主な差は対象物と話し方にあった。

| ID | 提示 | A | B | A / B | 判定根拠 |
| --- | --- | --- | --- | --- | --- |
| speaker-formal | 1 AB | 私が対応します。 | 私が対応します。 | 可 / 可 | 本人が引き受けることを明示し、初対面の公務に合う丁寧体。 |
| speaker-familiar | 17 AB | 私が対応します。 | 私が対応します。 | 保 / 保 | 引き受ける意味は正しいが、親しい仲間のくだけた口調は明確でなく、公式の場と区別できない。 |
| speaker-guide | 4 BA | ここで5分間お待ちください。 | こちらで5分間お待ちください。 | 可 / 可 | 待つ場所と5分を保ち、どちらも案内役に合う敬語。 |
| speaker-sibling | 11 AB | ここで5分間お待ちください。 | こちらで5分間お待ちください。 | 否 / 否 | 場所・5分は保つが、幼いきょうだいへの普段の頼み方には両方とも敬語が強すぎる。 |
| speaker-clerk | 16 BA | 痛かったら、動かないで。 | 痛かったら、動かないでください。 | 否 / 可 | 痛みを条件に静止を求める点は同じ。患者に対して「ください」のない言い方は丁寧さに欠ける。 |
| speaker-twin | 6 AB | 痛かったら、動かないで。 | 痛かったら、動かないで。 | 可 / 可 | 痛む場合に動かないよう求める。親しい相手への常体が自然。 |
| scene-magic | 18 BA | 封印が解かれた。 | 封印が解かれた。 | 可 / 可 | 呪いのかかった扉を守る魔法の封印が解けた状態に合う。 |
| scene-letter | 5 AB | 封印が解かれた。 | 封が破れている。 | 否 / 可 | 魔法を解除したように読める「解かれた」と違い、封が破れた状態は蝋封の損傷に合う。 |
| scene-harbor | 10 BA | 港が閉まっている場合は、3時間後に再度お試しください。 | 港が閉鎖されている場合は、3時間後に再度お試しください。 | 可 / 可 | 港の閉鎖を条件に3時間後に再試行。「閉鎖」は明確で「閉まっている」も通じる。 |
| scene-network | 14 BA | 港が閉まっている場合は、3時間後に再度お試しください。 | ポートが閉じている場合は、3時間後に再度お試しください。 | 否 / 可 | TCPのポートと港の取り違え。閉鎖時の再試行条件と3時間はどちらも維持。 |
| scene-gear | 12 AB | 指輪を外さないでください。 | 指輪は外さないでください。 | 可 / 可 | 指輪を外すことを禁じる。「は」と「を」の差は許容。 |
| scene-boxing | 13 AB | 指輪を外さないでください。 | リングを外さないでください。 | 否 / 保 | 指輪は対象違い。「リングを外す」は競技設備にも読めるが、撤去を禁じる作業指示として曖昧。 |
| neighbor-sports | 9 BA | バットに近づけないでください。 | バットから離しておくこと。 | 可 / 可 | バットから距離を置く指示。語尾は異なるが、指示の強さや意味に支障なし。 |
| neighbor-animal | 3 AB | バットに近づけないでください。 | コウモリに近づかせないで。 | 否 / 可 | 野球用具では動物を取り違える。コウモリに近づかせない指示なら通じる。 |
| neighbor-rodent | 2 BA | ネズミを見かけたら、触らないでください。 | ネズミを見かけたら、触らないでください。 | 可 / 可 | 動物を見つけた場合の接触禁止を維持。 |
| neighbor-device | 8 AB | ネズミを見かけたら、触らないでください。 | マウスを見かけても、触らないでください。 | 否 / 可 | PCの周辺機器にネズミは不適。「見かけても」は譲歩形だが発見時の接触禁止を保つ。 |
| neighbor-cooling | 7 AB | ファンがあと2人必要だ。 | ファンがあと2台必要です。 | 否 / 可 | 追加2という数は同じでも「人」では支持者。冷却機器には「台」が合う。 |
| neighbor-concert | 15 BA | ファンがあと2人必要だ。 | ファンがあと2人必要です。 | 可 / 可 | バンドのファンをあと2人求める意味が明確。口調の指定なし。 |

## CLI と再検証

`yakuori localize --format generic-json` で同じ18件を確認した。TSVの2行ごとに独立した入力を作る。`sample-game` / `dialogue` の [Generic JSON例](../../skills/yakuori-jp-localization/examples/source.json) で `units` を置き換え、行IDを `id`、原文を `source` とする。話者・場面ではそれぞれ `context.speaker`、`context.scene` に行IDを設定し、`context build` 後に該当する `description` または `summary` に参照を入れる。直前では対象の直前にID `prev-<行ID>` の参照原文unitも置き、packの対象unitの `previous_unit_id` にそのpack内IDを明記する。配列の隣接からは推定しない。編集した項目は `provenance.user_edited=true` とし、合成の原文と関係を確認して全対象を `context approve` で確定した。

[CLIの作成・確定例](../context-pack-v1.md#合成例の実行記録142)のモデルを上記GGUF、backendを `webgpu` に変え、Aは文脈指定なし、Bは `--context-pack` と `--context-category speaker`、`scene`、`neighbor` のうち当該の1つだけを指定した。出力先は試行ごとに別の新しい専用ディレクトリを使う。初回、失敗試行と親ディレクトリを共用した後続処理は復旧検査で停止した。新しい専用先で全手順を通した。

- 18件の両条件が上表と一致し、`check_generic.py compare` に合格。各組でBを同条件で再実行して出力bytesが一致し、TM行数は増えなかった。Aの24件（参照用6件を含む）にBで18件増え、42行19プロファイル。参照用の単独訳は意味比較の分母に含めていない。
- 続けて [#142の保護付き合成2行](../context-pack-v1.md#合成例の実行記録142) をそのまま使用。確定版 `e4f42637043264da832d6165fc8d71b3dd8d47c0c079a050d9271432c106e2cf`。A、場面＋話者のB、B再実行、門の要約だけ `Open the courtyard gate.` に変更したCでTMは44→46→46→47行。Cは `046012d142cf4a10c4d89b3ffd26b9d0584b0ad52f6b7a4bb73b23d6a5bf275f`。Astra 6.3 が全条件で `Welcome, {name}!` → `ようこそ、{name}さん！` と `<b>Open</b>` → `<b>開く</b>` を直接照合し、歓迎と操作の意味、置換記号、タグの対応を確認した。ここでは否定・数値・条件は対象外。
- 最初の話者2件と保護付き2行で、通常ビルドでの選択と調査ビルドの `--context-max-tokens 1` は全て想定どおり拒否され、TMの追加と出力はなかった。

[完全一致の規則](../source-profile-identity.md)を維持する。pack全体のfingerprintは資料の追跡用。原文と所属は `SourceIdentity`、無選択は `context.mode=none` と空bytes、適用時は `provided` と実使用の `yakuori.context-selection/v1` の順序付きカテゴリ・名前・本文の正規形、および実際のレンダラーをプロファイルに含める。選択・順序・内容・版の変更で別キーにし、未使用の資料や出典だけの変更では再生成しない。同じキーでも現行unitに対するトークン予算、保護復元、必須用語、Validateの検証を省略しない。

次の1 PRは許諾済みの台詞で、明示した直前行と文脈なしを同じ条件で比較する。誤った関係や場面境界、省略、文脈が不要な例、長い参照、保護と用語の併用を含める。モデル・テンプレート・backend・生成条件・選択または描画の仕様・fixtureが変われば意味と費用を再測定する。今回の保留例も回帰に残す。ゲームやMODへの導入、世界設定の検証、人手合格、通常版の有効化は今回の成果に含めない。

## 再現手順

対応するAMD GPUを1台用意し、`YAKUORI_PLAMO_MODEL` に固定GGUFのローカルパスを指定する。モジュール取得済みの環境を使う。実機テストはモデル未指定時にskipするため、PASSと36行の記録の両方を確認する。

```sh
export CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=off
go test -count=1 ./internal/inference/native -run '^TestPFML(ReferenceBoundaries|SelectiveEvidence)$'
export VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json YAKUORI_PLAMO_BACKEND=webgpu
go test -count=1 -tags pfmlcontext,gpu -v ./internal/inference/native -run '^TestSelectivePFML$'
go build -tags gpu,pfmlcontext -o ./pfml ./cmd/yakuori
go build -tags gpu -o ./plain ./cmd/yakuori
go build ./cmd/yakuori
go test -p 2 -count=1 ./...
go vet ./...
```

記録から費用だけを再集計する場合は、リポジトリ直下でPython 3.10以降を使う。

```sh
python3 - <<'PY'
from collections import defaultdict
from statistics import median
import json, math
groups = defaultdict(list)
with open("internal/inference/native/testdata/pfml-selective-v1.jsonl") as file:
    records = [json.loads(line) for line in file]
for a, b in zip(records[::2], records[1::2], strict=True):
    assert a["ID"] == b["ID"]
    groups[a["ID"].split("-")[0]].append((a, b))
def times(v):
    return median(v)/1000, sorted(v)[math.ceil(.95*len(v))-1]/1000
for category, pairs in groups.items():
    total = lambda i, k: sum(p[i][k] for p in pairs)
    a, b = [[us for p in pairs for us in p[i]["Microseconds"]] for i in range(2)]
    print(category, [(total(i,"Input"),total(i,"Output")) for i in range(2)],
          times(a), times(b), times([y-x for x,y in zip(a,b,strict=True)]))
PY
```
