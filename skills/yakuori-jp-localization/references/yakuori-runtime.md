# 実行条件と復旧

## 実行前

```sh
command -v yakuori
yakuori --help
yakuori localize --help
yakuori context --help
yakuori doctor
yakuori doctor --check-model --backend cpu
```

CLIは登録・選択済みのローカルモデルを使う。実際に選んだbackendで診断し、要求・実効backend、モデルID・SHA-256、GPU名、常駐経路を記録する。モデル取得・選択変更は許可された範囲だけで行う。失敗したときも暗黙に切り替えない。

| 経路 | 条件 |
| --- | --- |
| `cpu` | 標準ビルドの既定。PLaMo 3 Translate 0.8BのBF16 checkpointからのint4、GGUF Q4_K_Mの試験実績がある |
| `webgpu` | Linux/amd64、`-tags gpu`、AMD Vulkan。RX 9070 XTの[0.8B Q4_K_M によるW3実測](https://github.com/sh4869221b/yakuori/blob/main/docs/evidence/acceptance/plamo-08b-webgpu-2026-12-19.md)は3条件で実施。旧Indexの結果や意味品質と区別する |
| `rocm` | Linux/amd64、`-tags rocm`、HIP・HIPRTCと単一の可視GPU。RX 9070 XTの実測条件は[PLaMoの記録](https://github.com/sh4869221b/yakuori/blob/main/docs/plamo3.md)を参照 |
| `cuda` | Linux/amd64、`-tags cuda`、対応するNVIDIAドライバー |
| `openai` | 外部への送信と料金が発生し得る。明示指定、素材の送信許諾、固定モデルを満たす場合に限る |

ローカルビルドはリポジトリ直下で利用できる依存とGoを確認し、`CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=off go build -o ./yakuori ./cmd/yakuori` を使う。GPUは指定されたタグを `go build` の直後に追加する。PLaMoの非空Contextは通常ビルドでは非対応。用語と文脈を区別し、[Contextと辞書の手順](context-review.md)で対応範囲を確認する。モデルの利用条件と出力の配布条件も確認する。

## 翻訳コマンド

`--source-language`、`--target-language`、`--game`、`--artifact` を必ず明示。Generic JSONでは入力と完全一致させる。出力先は未使用の通常ファイルパスとし親ディレクトリを用意する。

```sh
yakuori localize --format generic-json --source-language en --target-language ja \
  --game sample-game --artifact dialogue --backend cpu \
  --output ./work/translated/dialogue.json ./work/extracted/dialogue.json

yakuori localize --format w3strings --source-language en --target-language ja \
  --game witcher3 --artifact sample-mod --backend cpu \
  --output ./work/translated/jp.w3strings ./work/extracted/en.w3strings
```

W3Stringsはversion 162のen/jpサブセット。CLIは入力に en または ja、出力に ja を指定する。入力ヘッダーと言語の一致が必要。英語ファイルの実物と、ゲーム側が期待するファイル名・パッケージ位置を確認する。

プレーンテキストは全文1 unitで保護の自動検出なし。プレースホルダーやタグを含む文章に使わない。

```sh
yakuori localize --format text --source-language en --target-language ja \
  --game sample-game --artifact plain --backend cpu \
  --output ./work/translated/plain.txt ./work/extracted/plain.txt
```

`translate` はUTF-8通常ファイルを受けてstdoutに訳文を出す。文字列位置引数、標準入力、旧設計の `--to`、`--adapter`、未実装の `--context` は仮定しない。`--glossary FILE` または `--dictionary FILE --dictionary-decisions FILE` を明示したローカル翻訳だけが対象の用語を使用する。Context Pack・辞書の利用は[context-review.md](context-review.md)を参照。

## 既定上限と運用

単一のGeneric JSONと各分割は入出力ともに1,495 UTF-8 bytes、76 units、各可変文字列980 bytes、原文合計1,036 bytes、JSON深さ5、保護spanは1 unitあたり64。出力のエスケープ・訳文追加も上限対象。W3Stringsも基準の既定artifact上限は1,495 bytes。textの原文上限は980 bytes。実モデルの出力枠は別に2048 tokens、context候補4096 tokens。単位の異なる制限を混同しない。

[複数バッチ](generic-json.md)の `batch run` は未翻訳の元JSONを256 KiB・4,096件まで受け付け、結合した出力を1,495 bytes × 実分割数までに制限する。各分割では入力が通っても出力が上限超過することがある。大きいゲームでの本格利用前に、現行CLIの設定可能範囲を確認し、小分割で運用できない場合は本体の制限改善を別タスクとする。サイズ制限を無効化する変更を勝手に加えない。

## 失敗時

- 使用法エラー、形式エラー、モデル／環境不成立、翻訳失敗、公開失敗を区別し、終了コードと診断を記録する。
- 出力親の `.yakuori-run-*`、stage、record、原文backupを無断削除しない。復旧エラーなら状態を保存して停止する。TM/registryを直接修正しない。
- 既定で既存outputは拒否される。`--in-place`、`--replace-output` はこのスキルの通常処理で使わない。
- ext4/Btrfsの対応条件を確認する。overlayfs等の未対応ファイルシステムでの公開失敗を回避するために安全性を無効化しない。
- JSON単位でTMのcommitは行われる。外部再構築失敗時や公開後失敗時にはcommit済み行が残り得る。全ゲームを跨ぐトランザクションではない。
- モデル・TMのXDG保存先を勝手に変更しない。入力上限やモデル互換性に阻まれたときは理由と未実施工程を報告する。
