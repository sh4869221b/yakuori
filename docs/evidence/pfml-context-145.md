# PLaMo 3 Translate の参照文脈を調べる（#145）

2026-12-19、#159 の main `f3216fae664d0fb532ea7e4c37d977b21386f706` にこの実験差分を適用した。指定の 0.8B で、原文と別の参考文脈を比較できる。`pfmlcontext` ビルドタグと、翻訳時の確定済み Context Pack の両方が必要。通常ビルド、文脈なしの翻訳、抽出用 `context build --infer` は変更しない。その後の[カテゴリ比較と採否（#25）](pfml-selective-25.md)でも、通常ビルドは変更していない。

## 一次資料と境界

[PFN の翻訳手順](https://huggingface.co/pfnet/plamo-3-translate-0.8b/blob/81cf269eda669a128657aae7337fe6518eda772a/README_ja.md)で指定する参考文脈を、[公式 GGUF テンプレートの該当箇所](https://huggingface.co/pfnet/plamo-3-translate-0.8b-GGUF/blob/437115d67f543bcf630eac1cdc0735f8cdee4b2e/chat_template.jinja#L229-L250)と照合した。モデルは [Q4_K_M の固定ファイル](https://huggingface.co/pfnet/plamo-3-translate-0.8b-GGUF/blob/437115d67f543bcf630eac1cdc0735f8cdee4b2e/plamo-3-translate-0.8b-Q4_K_M.gguf)（573,126,848 bytes）。モデル SHA-256 は `70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6`、内蔵テンプレートは `ad7eb87b161c6792be070d777a9f9da50c9e57a77e1fa5cca3a24b91b6bdb9e9`。両方が一致したローカルモデルだけを許可する。#134 の旧 HF テンプレートにも同じ欄はあるが、今回の対象はこの GGUF だけ。

- `dataset` の後、`glossary` と `input` の前に1個の `context` 欄を作る。区切りはテンプレートの制御トークン。参照内容は1つのリテラル文字列。本文の保護・復元、翻訳先、停止条件は通常の PFML と共通。
- Resolver で選択された順に `World: `、`Scene: `、`Speaker: `、`Previous line: ` のいずれかと内容を連結する。話者名と説明が揃えば間に改行を入れ、項目間は空行で区切る。これらは今回の参照文の書き方で、PFML の制御構文には加えない。参照の予約マーカーや保護トークンは拒否する。
- レンダラーは `plamo3-translation-resolved-context-v1`。順序、カテゴリ、実際の名前と記述を含む選択内容の正規形とレンダラーを unit 別の完全一致キーに含める。未選択の項目は含めない。TM 候補でも実トークン予算と現行 unit での検証が必要。
- [境界テスト](../../internal/inference/native/pfml_context_test.go)は Jinja2 3.1.6 でこの内蔵テンプレートをレンダーして求めた3本の SHA-256 とGo側のバイト列を照合する。`messages` はテストの保護済み原文だけの user 1件、`source_lang=en`、`target_lang=ja`、`glossary` は seal と封印の対応、`add_generation_prompt=true`、`bos_token=<|plamo:bos|>`。`context` は未指定相当、場面のみ、場面＋話者の順。モデル不要の試験に Jinja の実行依存はない。

## 合成条件での実測

Ryzen 7 9700X、Radeon RX 9070 XT、Linux amd64、RADV GFX1201、Go 1.27.5、CGO無効。原文 `The seal is broken.` は全件共通。参照は A がなし、B が `Scene: The door is protected by a spell.`、C が `Scene: The wax on the envelope has a crack.`。各 backend で1回ロードし、A のウォームアップ後に3条件の全6順列を実施した。各条件6回。greedy、最大128出力トークン、30秒、停止 ID 1 / 16、4096トークンの枠。全18生成ずつが Stop で各条件の出力は安定。以下は `Generate` 単独の時間で、モデルロード・入力作成・公開は除外した。6回のため中央値と最大値を示す。

| 条件 | 入力 / 出力 tokens | CPU 中央 / 最大 ms | WebGPU 中央 / 最大 ms | 合成例の出力 |
| --- | ---: | ---: | ---: | --- |
| A | 24 / 5 | 87.465 / 90.191 | 27.704 / 28.190 | 封印が解かれた。 |
| B | 36 / 5 | 104.599 / 105.799 | 35.444 / 37.326 | 封印が解かれた。 |
| C | 36 / 4 | 96.939 / 97.349 | 32.115 / 32.379 | 封が破れている。 |

Astra 6.3 による予備確認では、B は魔法で守られた扉、C は封筒の封と解釈しており、両方とも対象と状態に合う。A だけではどちらの意味か確定できない。原文1件の合成例では場面カテゴリ全体の改善を保証できない。用語の影響は境界テストだけで扱い、この実測に含めていない。

## 再現

`YAKUORI_PLAMO_MODEL` には上記のローカルファイルを設定する。GPU の手順は指定した AMD の ICD とデバイスがある場合だけ実行する。

```sh
export CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=off
go test -count=1 ./internal/inference/native -run '^TestPFMLReferenceBoundaries$'
YAKUORI_PLAMO_BACKEND=cpu go test -tags pfmlcontext,cpusmoke -count=1 -v \
  ./internal/inference/native -run '^TestPFMLReferenceTrial$'
VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json YAKUORI_PLAMO_BACKEND=webgpu \
  go test -tags pfmlcontext,gpu -count=1 -v ./internal/inference/native -run '^TestPFMLReferenceTrial$'
go build -tags pfmlcontext -o ./yakuori ./cmd/yakuori
```

[実モデル試験](../../internal/inference/native/pfml_context_trial_test.go)は入力のフィンガープリント、実プロンプトの SHA-256、トークン数、各回の時間と合成訳を表示する。分割した入力と制御文字を含む全文のトークン列も照合した。

CPU 版 CLI では空の専用 TM でこの GGUF を選び、[#142 と同じ合成2行と確定手順](../context-pack-v1.md#合成例の実行記録142)を使う。各試行は別の非公開出力先にする。確定版は `e4f42637043264da832d6165fc8d71b3dd8d47c0c079a050d9271432c106e2cf`。通常ビルドでの明示選択、調査ビルドでの `--context-max-tokens 1` は無公開・TM登録なし。文脈なし、場面＋話者、同条件の再実行、gate の summary だけを `Open the courtyard gate.` に変更した試行の順に、累計 TM 行数は 2 → 4 → 4 → 5、異なるプロファイルは 1 → 3 → 3 → 4。4回とも 554 → 630 bytes で同じ訳を公開し、挨拶と開く操作、置換記号、タグが維持された。

この実験は #146 の W3 実測や #87 の意味品質票には含めない。#25 に引き継ぐ場合は、比較ごとに対象のカテゴリだけを明示し、同一の入力・モデル・backend・policy、提示順、否定・条件・用語・保護を含む評価結果と費用を記録する。
