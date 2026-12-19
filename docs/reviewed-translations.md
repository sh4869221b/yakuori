# 外部レビュー済み訳を取り込む

ローカルの `localize` は、手元でレビューした復元済み訳を `yakuori.reviewed-translations/v1` で受け取ります。原文と元の出力、編集履歴、変更理由は別の非公開ファイルに残してください。翻訳品質の試験票やContext Packの承認とは別の操作です。#78 の人手票や #87 の評価記録は受け取りません。

## 手順

既存のローカルモデルを選び、使用を許可された入力を用意します。モデルとbackendは原文に対応する翻訳条件を再現し、トークン化と予算検査に使います。テンプレート作成と取り込みで生成は行いません。`text`、`generic-json`、`w3strings` は通常の対応範囲に従います。出力は既存ファイルを置換しない新規作成のみです。外部APIは指定できません。

以下はリポジトリの[合成2行](../skills/yakuori-jp-localization/examples/source.json)を利用するLinuxの例です。ext4またはBtrfs上の非公開ディレクトリで実行します。例ではリポジトリ直下からの相対パスを使います。

```sh
set -eu
umask 077
mkdir edits result
src=skills/yakuori-jp-localization/examples/source.json
./yakuori localize --format generic-json --game sample-game --artifact dialogue \
  --source-language en --target-language ja --backend cpu --review-template \
  --output edits/template.json "$src"
cp edits/template.json edits/reviewed.json
```

`--review-template` は通常のImport、保護、リクエストの計画まで実行し、TMを開かずに非公開の雛形を保存します。原文・生成済みの訳を雛形に転記しません。名前空間、IDやダイジェストも非公開で扱ってください。

1. `binding` はファイルと各行の両方をそのまま保持します。原文、元の出力、文脈、該当する用語と保護をID単位で照合します。
2. `reviewer.kind` は実際の確認者が人なら `human`、AIなら `ai`。`name` は確認者またはモデルと版、`provenance` は出所を確認できる参照です。`license.name` に利用条件名を追加し、使用を認められた場合に限り `license.permission` を `allowed` にします。名前・出所・利用条件名はそれぞれ空白のみや制御文字を許さず256 bytes以内です。1ファイルにつき同じ確認者と出所を使います。これは申告の照合であり、確認者と権利を認証する機能はありません。
3. `mode` が `translate` の全行について、採用する訳を保護文字列の復元後の形で `translation` に、採否を `decision` に入れます。取り込めるのは `accept` と空白だけでない訳（各980 bytes以内）の組です。`pending`、`reject` は取り込めません。`preserve` は空原文や保護のみの行です。雛形の `decision` を `preserve`、訳を空文字のまま保持します。内部の保護トークンは入力しません。
4. 同じ原本・モデル・オプションを使い、新しい出力先に取り込みます。文脈を指定した場合も同じ条件を再現します。

```sh
./yakuori localize --format generic-json --game sample-game --artifact dialogue \
  --source-language en --target-language ja --backend cpu --reviewed edits/reviewed.json \
  --output result/translated.json "$src"
python3 -B skills/yakuori-jp-localization/scripts/check_generic.py compare "$src" result/translated.json
```

## 照合と失敗時の扱い

- レビュー票は最大256 KiBのUTF-8 JSONです。重複キー、未知フィールド、null、余剰・欠落・重複・並び替えを拒否します。元ファイルは通常どおり最大1,495 bytesです。レビュー票の上限は出力サイズを保証しません。
- `binding` は元ファイル全体のSHA-256、言語対、scope、実行profileに対応します。行にはadapter、形式版、stable ID、元の原文、保護とkey関係を含むsource identity、文脈の実効選択、描画版を含むunit profileの識別値を使います。SHA-256は小文字16進です。TMと同じ関数で現在の全キーを再構成してから外部レビューの条件を加えます。
- [中立辞書](neutral-dictionary-v1.md)と同じ許諾・出所の検査を利用します。レビュー票は全IDを現在のimportに照合するため、辞書の部分一致や参照候補への降格を行いません。既存の確定訳と矛盾する変更は拒否します。
- 現在のunit・保護・必須用語・共通本文検査、閉じたstageの再読取り、最終比較がすべて成功して初めてTMをcommitし、安全公開します。出所、確認者種別、確認者、許諾、決定と訳文を `external_review` として各完全一致キーに含めます。通常の生成行・辞書訳・別の確認者と混ぜません。既存行も再検証します。
- 失敗時は標準の公開・復旧規則に従います。未完了の記録や作業ディレクトリは削除しません。失敗した試験と別の試験には別々の出力ディレクトリを使います。commit後の公開失敗はcommit済みの行を巻き戻しません。

## 2026-12-19 の確認（#143）

Linux / Btrfs、CGO無効、CPU、PLaMo 3 Translate 0.8B Q4_K_M（SHA-256 `70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6`）。Astra 6.3が同梱の合成原文と[訳例](../skills/yakuori-jp-localization/examples/translated-example.json)を直接照合しました。`inn-001` は歓迎の意味と名前の保護が保たれ、呼びかけの敬称も自然です。`gate-001` は開く操作と対タグを保持しています。原文にない説明や欠落はなく、否定・条件・数値は対象外です。2行を `ai` として採用し、新規公開630 bytes、レビュー由来のTMは2件、再実行も同じ出力と件数でした。`gate-001` の対タグを外した反例は検証失敗、未公開、レビュー由来の新規TMは0件でした。人手レビュー、実MOD、GPUはこの試験の対象外です。

モデル不要試験は `CGO_ENABLED=0 go test -count=1 ./internal/cli -run 'Test(ReviewedTemplate|ExternalReview)'`。公開経路の試験には非rootのLinuxとext4またはBtrfs上の `TMPDIR` が必要です。
