# Native inference

## OVERVIEW
PLaMo 3 Translate・Index・Qwenのモデル読み込み、トークン化、生成を扱う。

## WHERE TO LOOK
| 変更対象 | 場所 | 契約 |
|---|---|---|
| loadとsnapshot | `load.go` | 同じsnapshotをmodelとtokenizerへ渡す。PLaMo bundleは同じprivate directoryへ展開 |
| 公開optionと状態 | `engine.go` | Open / OpenWithOptions / Info |
| request構築 | `request.go`, `template.go`, `index_template.go`, `plamo3.go` | template allowlist |
| 生成と終了分類 | `generate.go`, `finish.go` | drain後にactive状態を解除 |
| Close連携 | `close.go` | active生成の取消しと完了待ち |
| モデルと生成 | `model/`, `tokenizer/` | CPU と GPU で重みの解釈、トークン ID、greedy 生成を共有 |
| GPU演算 | `vulkan/`, `cuda/`, `rocm/`, `internal/resident/` | Linux/amd64の明示ビルド。Vulkan・CUDAのカーネル変更時は各タグ付きの `go generate` で再生成。ROCmはCUDAと共有のソースをHIPRTCでコンパイル |
| 実model検査 | `cpu*_smoke_test.go`, `cuda*_test.go` | 専用tagとmodel環境変数 |

## CONVENTIONS
- バックエンドは明示的な `cpu` / `cuda` / `webgpu` / `rocm`。既存の `webgpu` はAMD discrete Vulkan adapter 1台でのVulkan直接実行。BF16は読み込み時に量子化し、GGUFのK量子化は元のブロックを使う。
- loaderは元の可変pathではなくprivate snapshotを使う。
- snapshotは0400にし、load処理終了時にunlinkする。PLaMo bundle展開先も0700/0400でload後に削除する。
- 生成ごとに位置0から開始し、別リクエストのKV・再帰状態を参照しない。
- PLaMo requestはPFML専用rendererを使い、本文とglossaryの予約markerを拒否する。
- 登録modelの期待SHA-256は実際のload snapshotと比較する。
- 埋込みtemplateは既知Qwen/Index文字列との完全一致、PLaMoは封入configまたはGGUFのplamo3識別子と公式templateの固定SHA-256のみ受理する。
- 実効contextはmodel上限・設定上限・GPU resident上限から決まる。
- 同じEngineで同時生成はせず、active中は `ErrBusy`。
- 異なるrequest identityは `ErrForeignRequest`。
- token streamをdrainしてから `activeDone` をcloseする。
- 終了分類の優先順位はtimeout、cancel、decode error、clamp、budget整合、MaxTokens、Stop。
- 並行状態の試験は `testing/synctest` を使う既存テストを参照する。

## ANTI-PATTERNS
- 明示GPU指定ではbackendまたはresident実行の不成立をエラーにする。
- clampされた要求を成功として扱わない。
- tokenizerやmodelが元pathを再openする経路を作らない。
- smoke testの通常unit testへの置換を実model検証と報告しない。
- 実model試験は `cpusmoke` / `gpu` / `rocm` / `cuda,cudasmoke` と対応する `YAKUORI_*` を確認する。
