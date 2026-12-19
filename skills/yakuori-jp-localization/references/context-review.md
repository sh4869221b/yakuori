# 文脈・用語・意味レビュー

## 重要な実装境界

`context build`、`context validate`、`context approve` の後、通常ビルドではローカルの対応ChatMLモデルだけが `translate` / `localize` で `--context-pack FILE` を使える。全レコード確定済みの翻訳用コピーを用意し、既定の作品設定に加えて試す項目だけ `--context-category scene`、`--context-category speaker`、`--context-category neighbor` で指定する。未確定を含む原本は保持する。入力のSHA-256、実際の選択、モデルと予算を照合する。タイトルや参照IDしかない場合は本文の裏付けを得るまで適用を報告しない。中立辞書の扱いは下記参照。

PLaMo 3 TranslateのPFMLテンプレートは翻訳・用語集向けで、基準では `context build --infer` と空でない解決済みContextを用いた翻訳が未対応。[調査用ビルド](https://github.com/sh4869221b/yakuori/blob/main/docs/evidence/pfml-context-145.md)だけが固定の0.8Bで翻訳時のPFML文脈を試せる。抽出用の `--infer` は使えない。ChatML GGUFでの候補生成と分ける。GPU動作と意味品質は別々に検証する。

## Context Packの作成

Generic JSONに話者／場面の安定した参照を抽出した後、構造だけの候補を作る。ネットワークもモデルも不要。同梱デモで試す場合は以下の `./batches/dialogue.json` を `./run/source.json` に置き換える。

```sh
mkdir -p ./context/candidates
yakuori context build --source-language en --target-language ja \
  --game sample-game --artifact dialogue --output-dir ./context/candidates \
  ./batches/dialogue.json
# 成功時の candidate: 行で報告された実ファイルを使う
yakuori context validate ./context/candidates/context-candidate-EXAMPLE.json
```

候補ファイル名は実際の出力に置換すること。構造抽出では `speaker`、`scene` が一致する同一artifact内の参照を扱い、原文一致や配列の隣接から人物や場面を推測しない。

候補の世界観、話者の氏名／一人称／敬語／関係、場面、用語を根拠付きでレビューする。直接参照可能な原文・公式説明・構造情報を優先する。推測はcandidateのままにし、同名人物を別IDで管理する。`context approve` の前に、根拠を読んで採否を決め、採用IDを明記する。

最初のbaseは `examples/context-base.json` のように同一ゲーム・言語を設定した空packを使用できる。既存の確定packがあればそのsnapshotを使う。原artifact digestや同一IDの衝突を解決せずに上書きしない。候補の状態を手書きで確定に変えるだけでは承認操作としない。

```sh
yakuori context validate ./context/reviewed.json
yakuori context approve --base ./context/base.json --output ./context/approved.json \
  --accept EXACT_REVIEWED_ID ./context/reviewed.json
yakuori context validate ./context/approved.json
```

採用する正確なIDごとに `--accept` を繰り返す。全件自動承認しない。未確認の項目と、出典の確認状態を維持する。Context Packのfingerprintとartifact digestを記録し、入力が変われば再照合する。文脈付き実行と文脈資産を作っただけの場合を報告上も区別する。

明示的な許可とChatML GGUFの適合性があれば、`context build --infer --backend cpu ...` を候補作成に用いられる。生成された内容は候補であって確定情報ではない。モデル切替を無断で行わない。

## 用語・辞書

用語・既存訳に、原文、訳文、種別、作品／artifact、安定ID、話者／場面、出典、ライセンス、許諾、確認状態、採否を記録する。公式訳・シリーズ用語は利用条件を確認して参照する。無断転載や別作品の訳文の機械的流用をしない。

Yakuoriの中立辞書v1は `version` と `entries`、各行の `id`、`kind` (`term` / `translation`)、言語対などを扱う。詳細は[中立辞書の契約](https://github.com/sh4869221b/yakuori/blob/main/docs/neutral-dictionary-v1.md)。ローカルの翻訳CLIでは `--dictionary FILE --dictionary-decisions FILE` で原本のSHA-256と全IDの採否を照合する。利用条件を手元で確認した用語だけなら `--glossary FILE` の配列で指定できる。必須は `mandatory`、推奨は `prefer`、原文維持は `protect`。参照止まりや不一致の診断を確認し、競合した場合は訳を公開しない。`examples/neutral-dictionary.json` は合成された候補の例で、承認済み翻訳の取込みを意味しない。

既存訳を採用するには許諾、現在の原文、言語、ID、場面・話者、保護制約を照合する。同一原文だけでは十分ではない。競合する訳は保留する。

## 外部レビュー済み訳

`localize --help` を確認し、[外部レビュー票の手順](https://github.com/sh4869221b/yakuori/blob/main/docs/reviewed-translations.md)に従う。原文を対象に `--review-template` で雛形を作り、同じモデル・backend・文脈で `--reviewed FILE` を指定する。AIは `ai` とモデル版、人手は `human` と確認者を記録する。利用条件を確認し、原文と訳を読んで採用できる行だけに `accept` を付ける。未採用行を残したまま全件の受理や公開を主張しない。

## 役割分担とレビュー順序

1. Codexが用語・人物・設定の出典を収集しレビュー資産を作る。未確認事項を確定しない。
2. Yakuoriが本文の候補生成・構造検証・既存のTM再利用を担当する。通常の翻訳が用語や文脈を実際に使うことを確認できない場合は、その状態を報告する。
3. Codexが全件を可能な範囲で対訳確認。UI短文、否定、数字、条件、人物の口調、同名人物、複数の意味を持つ用語、固有名詞、クエストの手がかりを優先する。
4. 手動修正はID単位。原文のSHA-256（UTF-8 bytes）、現在訳、新訳、理由、根拠、レビュー状態を保存する。広域の正規表現置換は原則避け、適用範囲を特定する。
5. 修正後、対象ゲームのパーサーと独立した検証器で全保護・書式・長さ・用語・エンコードを検査する。検証手段がなければ最終配布を止める。外部修正は取り込みと検証の記録を確認してから受理・TM登録を報告する。

## 意味の評価記録

Yakuoriの[#87](https://github.com/sh4869221b/yakuori/issues/87)では、Astra 6.3自身が利用許諾のある原文と各訳を読み、利用者の確認を待たずに判定する。実行していない評価には評価者名を付けない。AI評価と人手票を別に保持し、過去の不合格や未評価を上書きしない。

- W3の実測比較は[AI評価票の手順](https://github.com/sh4869221b/yakuori/blob/main/docs/evidence/acceptance/README.md#ai-semantic-review)を使う。`generate-ai` で条件ごとに独立した空票を作り、評価者が読んで記入後に `summarize-ai` で照合する。旧人手票にAIの判定を追記しない。空文字の意味と指定外の用語は対象外とし、空の保持・余計な挿入は確認する。
- 評価者の種別・版、日付、実MOD／自作の別、fixture・unit ID、原文と出力の参照・digest、製品版、モデル、backend、profile、run、基準版を結び付ける。
- 同一入力で条件を一つだけ変え、可能なら条件名を伏せて表示順を入れ替える。判定と根拠を確定してから対応表を開く。TM再利用を新しい出力として加算しない。
- 主体・動作と誤訳、否定・条件・数量、省略と追加、指定用語、読みやすさ、タグ・置換記号を個別に確認する。不明な対象を補わず保留とする。出力の一致や検証スクリプトから意味評価を作らない。
- 件数、失敗理由、保留、未評価の範囲をカテゴリ別に報告する。複数試行から成功した行だけを選ばない。本文を含む詳細票は非公開とし、利用許諾を確認した集計だけを共有する。

参考: [Context Pack v1](https://github.com/sh4869221b/yakuori/blob/main/docs/context-pack-v1.md)。
