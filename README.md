# Yakuori（訳織り）

ゲームのID・tag・placeholder・binary構造を保持するローカライズ基盤です。標準ビルドはPure Goです。翻訳CLIは全文 `text-v1`、[Generic JSON v1](docs/generic-json-v1.md)、[Witcher 3 `.w3strings` Adapter](docs/w3strings-adapter.md)によるversion162 en/jp入力・日本語出力のbinary形式を扱います。

Codexでゲーム別の調査、無翻訳の往復、抽出、翻訳後の照合と再構築を進めるには、[公式日本語化スキルの導入と合成例](skills/yakuori-jp-localization/README.md)を参照してください。

## 状態

#2のGo基盤に加え、Linux向けの安全な公開・復旧（#9/#10）、全件生成・保護復元・最終artifact検証・一括TM commitを行うCore、明示的にCPU/CUDA/WebGPU/ROCm/OpenAIを選べるinference Engineを実装しています。`translate` と `localize --format text` は選択済みローカルmodel、canonical profile、SQLite TM、既存Coreへ接続されています。text Adapterは入力全体を1 unitとして扱い、同じsource/profileの完全一致候補も現在の検証を通します。`localize --format w3strings` も同じ選択済みmodel・canonical profile・SQLite TM・Core・公開処理へ接続され、同一原文の再実行では検証済みTM候補を再利用します。PLaMo 3 Translate の 0.8B・2B・8B・31B は独自の推論実装で扱います。対応形式と実測条件は[PLaMo 3 の導入手順](docs/plamo3.md)に記載しています。従来のRTX 4070によるW3の実GPU記録と、現主機RX 9070 XTの受入れ基準は[受入れ資料](docs/evidence/acceptance/README.md)を参照してください。実MOD訳の意味品質はv1の構造検証とは別に評価します。releaseはまだありません。CUDAはLinux amd64向けのoptional build tagと実行時のNVIDIA driverが必要です。ローカルEngineは同じmodel snapshotのtokenizer/templateでrequestを一度構築し、固定greedy policyと正確なtoken countを使います。取消し時は生成をdrainしてからEngineをCloseします。[CPU wrapperの再現方法と制限](docs/cpu-inference-spike.md#production-wrapper-12)と[CUDA wrapperの実測と制限](docs/cuda-inference-spike.md#current-52-product-wrapper-result-2026-10-10)を参照してください。

- [実装計画とissue index](https://github.com/sh4869221b/yakuori/issues/1)
- [PLaMo 3 Translateの導入・実モデル検証](docs/plamo3.md)（Built with PLaMo）
- [翻訳モデルの実行方針と比較調査の記録](docs/research/translation-model-selection.md)

このrepoはコードと再現用技術資料を扱います。非公開の設計資料の全文は含みません。実装済みの契約・再現手順・制限は、このREADMEとリンク先のrepo内ドキュメントを参照してください。

## v1の採用方針

- Linux、Go 1.27.3。CPU・CUDA・AMD Vulkan・ROCm はいずれも `CGO_ENABLED=0` でビルドします。Linux/amd64 で CUDA は `-tags cuda`、AMD Vulkan は `-tags gpu`、ROCm は `-tags rocm` を指定します。
- 新規の実モデル翻訳・検証には PLaMo 3 Translate 0.8B（登録例のIDは `plamo3-08b`）を使います。Linux/amd64 の CPU と Radeon RX 9070 XT で英日・日英を確認しています。モデル、機能、実行環境の条件がそろわない項目は理由付きで未実施とし、実行して失敗した項目は失敗と記録します。[導入手順・適用範囲](docs/plamo3.md#real-model-runs)
- ローカルの推論・トークン化・生成は `internal/inference/native` が担当し、ファイル形式の解析と CPU 演算に aikit/v2 を使います。TMは`database/sql`とCGO-free SQLiteを使用します。採用済みの依存pin、text-v1上限とmodel fixtureは[基盤契約](docs/foundation.md)および受入れ記録を参照してください
- 未検証candidateを確定せず、1 unitでも失敗なら成果fileを公開しない。生成の自動retryなし
- TMはsource/profileの完全一致＋現在unitでの再検証
- 最終staged artifact検証 → 短いTM commit → 安全なpublish。既存outputは既定拒否、明示時のみ置換
- 同一pathでは原文backupをrenameして保持。2 rename全体は非atomicで、backup上書きや復旧先の他fileの自動置換は禁止
- 通常I/O失敗とプロセス停止からの安全な復旧を対象とし、電源断耐性はv1の正式保証外
- ローカルbackendでの翻訳処理はoffline。取得は明示的な `models pull`（GGUF限定、絶対HTTPS URL、期待size・SHA-256・digest出所指定）と、指定されたローカルfileまたはPLaMo 3 checkpoint directoryを読む `models import` の2経路のみ。自動取得・更新や既存IDの上書きは行わない。取得元・期待値・digest出所の意味と取得履歴・失敗・取消し・残骸の扱いは「ローカルmodelの登録」を参照。MVP完了には実GPUで翻訳したMODの独立読み取りと明示CPU回帰が必要。代表訳はAstra 6.3が原文と出力を照合し、AI評価と過去の人手評価を区別します。結果はv1後の [#87](https://github.com/sh4869221b/yakuori/issues/87) で扱います

CLI・XDG namespaceは`yakuori`。旧Kotobaのコード・設定・TM・registryを暗黙移行しません。single binaryはmodel本体やGPU driverの内包を意味しません。

## テキスト翻訳

以下のCPU実行例では、PLaMo 3 Translate 0.8Bを登録し、`./yakuori models use plamo3-08b` で選択します。ローカルbackendは選択済みのモデルを使います。翻訳commandにmodel overrideや標準入力の入口はなく、`SOURCE` はregularなUTF-8 file pathです。`--backend` は `cpu` が既定で、ほかのbackendは明示的に指定します。CUDAにはLinux amd64向け `-tags cuda` buildとNVIDIA driverが必要で、失敗時にCPUへ切り替わりません。[PLaMoの取得・登録手順](docs/plamo3.md#get-and-select-the-model)

```sh
./yakuori translate --source-language en --target-language ja --game qa --artifact sample --backend cpu ./source.txt
./yakuori localize --format text --source-language en --target-language ja --game qa --artifact sample --backend cpu --output ./translated.txt ./source.txt
./yakuori localize --format text --source-language en --target-language ja --game qa --artifact sample --backend cpu --output ./translated.txt --replace-output ./source.txt
./yakuori localize --format text --source-language en --target-language ja --game qa --artifact sample --backend cpu --in-place ./source.txt
```

言語、game namespace、artifact namespaceは空でない値を明示します。CLIは値を正規化したり、file pathからnamespaceを推定したりしません。`translate` は全文をstdoutへ返します。`localize` では `--format` で形式を明示し、`--output OUT` で新規公開、`--output OUT --replace-output` で既存出力の置換、または `--in-place` で原文をbackupとして残す置換をします。`--replace-output` には `--output` が必要で、公開モードは同時指定できません。

`--format text` は全文を一つのunitとして扱う `text-v1` です。tagやplaceholderらしい箇所を自動検出して保護する機能はありません。現在の `DefaultLimits` はartifact 1495 bytes、unit 76、unit text 980 bytes、total text 1036 bytes、segments 76、context候補4096 tokens、最大出力2048 tokensです。text-v1は一つのunitなのでsource textは最大980 UTF-8 bytesです。人手による翻訳品質の受入れは未実施です。

### 確定済み文脈の利用

`translate` と `localize` の `--context-pack FILE` でローカルの対応ChatMLモデルに[検証済みの文脈](docs/context-pack-v1.md#翻訳時の明示指定)を渡せます。指定しなければ従来と同じ経路です。通常ビルドではPLaMoのPFMLや外部APIには渡せません。固定した0.8Bの[PFML文脈実験](docs/evidence/pfml-context-145.md)には専用ビルドを使います。話者・場面・直前の原文は個別の明示指定が必要です。

### 用語・辞書とレビュー済み訳の取り込み

ローカル翻訳では `--glossary FILE` で採用済み用語を、`--dictionary FILE --dictionary-decisions FILE` で[出典と採否を管理する中立辞書](docs/neutral-dictionary-v1.md#翻訳cliで使う)を指定できます。用語の提示・必須化・保護と、場面を照合した既存訳の利用に対応します。

`localize --review-template` で原文と有効な翻訳条件に対応する雛形を作れます。確認者を人またはAIとして記録し、全候補を `--reviewed FILE` で検証してから新規公開します。[取り込み手順と失敗時の扱い](docs/reviewed-translations.md)を参照してください。

### 任意のOpenAI API backendの指定方法

OpenAI API を使う場合は `--backend openai` と日付付きモデル snapshot を `--openai-model` で明示し、環境変数 `OPENAI_API_KEY` を設定します。実行時には原文を含むリクエストが OpenAI に送信され、API 利用料金が発生し得ます。入力トークン数は Responses API の計数 endpoint で確認し、生成結果の usage と一致しない場合は失敗します。レスポンスの保存は無効にし、モデルの sampling は provider 既定値です。snapshot 名は翻訳メモリの識別に含まれます。実 API との通信は未検証です。

```sh
./yakuori translate --source-language en --target-language ja --game qa --artifact sample --backend openai --openai-model gpt-4o-2024-08-06 ./source.txt
```

## Generic JSON翻訳

大きな未翻訳入力は `yakuori batch plan SOURCE` で分割を確認できます。計画ではモデルも翻訳メモリも開きません。最大256 KiB・4,096件の入力を [`batch run` で順次翻訳](docs/batch-plan.md)し、全件の照合後に一つのJSONとして公開できます。中断した場合は `batch verify` で記録を照合し、`batch resume` で続けます。TMは各分割で確定します。

`localize --format generic-json` は外部ツールが抽出した [Generic JSON v1](docs/generic-json-v1.md) を翻訳します。CLIで指定する原文言語、訳文言語、game・artifact namespaceは入力JSONと完全に一致させます。

```sh
./yakuori localize --format generic-json --source-language en --target-language ja --game sample-game --artifact dialogue --backend cpu --output ./translated.json ./source.json
```

Yakuoriは、IDの順序と原文・保護範囲・context参照の対応を保持し、検証済みの訳文をIDごとに対応させたJSONを公開します。各unitとstaged JSONの検証がすべて成功した後にTMへ一括commitします。ゲーム形式の再構築と最終検証は外部ツールが担当します。外部ツールによる再構築や最終検証が失敗しても、commit済みのTM行は保持されます。

## Witcher 3 w3strings翻訳

`localize --format w3strings` はversion162 en/jp入力のbinary `.w3strings` 表を扱い、言語はprefixと最終suffixから判定します。`--source-language` は `en` または `ja`（binaryの `jp` は `ja` として扱います）、`--target-language` は `ja` のみです。対応していない言語・形式や別backendの指定はusage エラー（exit 2）として、model読込み前に拒否します。宣言言語が実際のheaderと一致しない場合（空表を含む）はimport段階で失敗し、TM行も出力も作られません。

```sh
./yakuori localize --format w3strings --source-language en --target-language ja --game witcher3 --artifact better-keybinds --backend cpu --output ./ja.w3strings ./en.w3strings
./yakuori localize --format w3strings --source-language en --target-language ja --game witcher3 --artifact better-keybinds --backend cpu --output ./ja.w3strings --replace-output ./en.w3strings
./yakuori localize --format w3strings --source-language en --target-language ja --game witcher3 --artifact better-keybinds --backend cpu --in-place ./en.w3strings
```

言語とgame・artifact namespaceの契約はtextと同じです。1つ目は新規公開、2つ目は既存outputの置換（原文は保持）、3つ目は原文をbackupとして保持した置換で、backupは原文と同じdirectoryに残ります。

importされた原文のkey関係（LE4 byteのopaque keyをIDへ結び付ける多対多関係）は、その同一import sessionとしてTM scopeへ束縛されます。明示的なscope Keysを指定した場合はUnitIDとraw keyの対の多重度込み完全一致が要求され、一致しなければlookup・生成に進まず `tm_begin` で拒否します。同じ原入力・namespace・canonical profileでの再実行は、現在の検証を通したTM完全一致候補だけで再利用し、生成0を返せます。source・decoded ID・key表・profile・game・artifactが変われば誤hitしません。

入力の既定上限はtextと同じartifact 1495 bytes、unit 76、unit text 980 bytes、total text 1036 bytes、segments 76のままです。日本語文字が翻訳に必須ではなく、そのままのproper nameや数値も共通検証の下で有効です。実ゲームでの動作確認、訳質・GPU性能の評価、他言語・他version対応は含みません。[Adapter契約](docs/w3strings-adapter.md)を参照してください。

## AMD GPUでの実行

既存の `--backend webgpu` で、AMD GPU 上の Vulkan 計算カーネルを直接実行します。
Linux/amd64、Vulkan 1.2 以降のローダーとドライバー、CPU からマップできる VRAM
（Resizable BAR）が必要です。モデルと KV キャッシュが収まらない場合はエラーになります。
CPU への自動切り替えはありません。Vulkan から見えるアダプターは AMD の単体 GPU 1台に限定します。
複数の ICD がある場合は、対象の ICD JSON を `VK_DRIVER_FILES` で指定できます。

以下は [PLaMo 3 Translate 0.8B を登録](docs/plamo3.md#get-and-select-the-model)した場合の例です。
大きいサイズを使う場合は、[モデル別のファイルと実測](docs/plamo3.md#real-model-runs)を参照してください。

```sh
CGO_ENABLED=0 GOTOOLCHAIN=local go build -tags gpu -o ./yakuori-gpu ./cmd/yakuori
./yakuori-gpu models use plamo3-08b
./yakuori-gpu doctor --check-model --backend webgpu
./yakuori-gpu translate --source-language en --target-language ja --game qa --artifact sample --backend webgpu ./source.txt
```

ROCm を使う場合は、Linux/amd64 で HIP と HIPRTC（`libamdhip64.so`、`libhiprtc.so`）を
読み込めるようにし、HIP から見える AMD GPU を1台に絞ります。
初回のモデル読み込み時に HIPRTC が対象 GPU 用のカーネルをコンパイルします。
HIP Graph で演算命令を再利用し、翻訳ごとに新しい入力で位置0から生成します。
重みと KV キャッシュを GPU に確保できない場合はエラーで終了します。

```sh
CGO_ENABLED=0 GOTOOLCHAIN=local go build -tags rocm -o ./yakuori-rocm ./cmd/yakuori
./yakuori-rocm doctor --check-model --backend rocm
./yakuori-rocm translate --source-language en --target-language ja --game qa --artifact sample --backend rocm ./source.txt
```

両方を同じバイナリで使う場合は `-tags gpu,rocm` でビルドします。
`localize --format w3strings` でも `--backend webgpu` または `--backend rocm` を選べます。
翻訳メモリはバックエンドと実装バージョンごとに区別します。[PLaMo 3 での速度比較](docs/plamo3.md#vulkan-and-rocm)を参照してください。

Vulkan の固定fixtureと計測コマンドは[AMD受入れ手順](docs/evidence/acceptance/README.md#amd-webgpu-vulkan-run)を参照してください。

## Build / test / run

Go 1.27.3を使用します（公式archiveとchecksumは[基盤の再現資料](docs/foundation.md)）。

```sh
CGO_ENABLED=0 GOTOOLCHAIN=local go build ./cmd/yakuori
CGO_ENABLED=0 GOTOOLCHAIN=local go test ./...
CGO_ENABLED=0 GOTOOLCHAIN=local go vet ./...
./yakuori --help
./yakuori doctor
sh ci/verify.sh
```

通常の `doctor` は保存先をstatし、小さなconfig/registryを読みますが、modelのhash・load、TMのopen、書込みはしません。欠落は表示し、既存の不正schemaや不安全なmodeは失敗として報告します。`doctor --check-model` は選択済みmodelを指定backendで開き、Engine情報を表示して閉じます。生成せず、snapshot directoryも作りません。翻訳CLIはモデルとprofileの準備後に実TMを開きます。`localize` はsourceをsnapshotし、output parentにmode `0700` の `.yakuori-run-<runID>` とmode `0600` のstage、`record.json` を作って検証・公開します。記録に本文やpromptは含めず、path・identity・hash・size・phase等のmetadataだけを含めます。in-placeの原文backupはsourceと同じdirectoryに置き、成功後も保持します。

失敗時のrun/stage/recordは自動削除しません。`Prepare` は新しいsource snapshotの前に記録と実fileを照合し、安全に戻せる原文backupを `RENAME_NOREPLACE` で復元します。`Publish` もbackup移動後の通常error・取消しで同じ復旧を試みます。復元時はbackupを原文pathへ移動し、公開済みの場合はbackupを保持します。旧stageの自動公開は行いません。記録の欠落・破損やfileの競合は `RecoveryError` と診断pathを返し、証拠を残して手動確認で停止します。`Run.Close` はFDとlockだけを解放し、cleanup commandはありません。CLIは公開primitiveの復旧契約を使用しますが、残ったrun/stage/recordの自動掃除はしません。実装範囲と検証結果は[Linux publication調査記録](docs/research/linux-publication.md)を参照してください。

CLIのexit code、stdout/stderr、設定のfallback、fake試験の入口、clean CIの再現方法・制限は[基盤契約](docs/foundation.md)を参照してください。Linux arm64はcross-buildのみで、実行対応は未検証です。詳細な非目標・依存関係・受入れ試験はissue indexを参照してください。

通常CIのclean gateはmodel不要です。`ci/verify.sh` は観測器自己試験、実binaryを使う取得失敗matrix、CLI/error matrixをmodelなしで走らせ、外部のmodel配布元には接続しません。PLaMoの実モデルsmokeは `cpusmoke` の `TestPlamoCPUCLI` で再現できます。GGUF固有の互換試験（`modelsmoke` / `offlinesmoke`、CUDA・driver不成立）は事前配置した固定fixtureで別に実行します。[PLaMoの実モデルsmoke](docs/plamo3.md#validation-record)

offline観測器 `ci/offline.py` は既定でstrictです。`--allow-nvidia-mps` を明示した場合だけ、完全にdecodeされた `connect(AF_UNIX)` のうち `/run/nvidia-mps/control` と `/tmp/nvidia-mps/control` への接続を許可IPCとして記録します。許可記録はJSONの `allowed_local` に入り、`attempts` は禁止試行だけを示し、raw `.trace` は変更されません。この例外はresolver/proxy、INET/INET6、宛先付きsend、その他のUNIX socket、未知または不完全なtraceを許可しません。

`offlinesmoke` のCLI fixtureは `YAKUORI_OFFLINE_BACKEND=cuda` の場合だけobserverへこのflagを渡します。backend未設定のmodel-free実行は `allow_nvidia_mps=false`、CPU実行もstrictのままです。通常CIは引き続きmodelを取得せず、GPU用の再現は固定pinのGGUFを事前配置したLinux/amd64 NVIDIA環境で行います。たとえばCLI matrixは次のように実行します。

```sh
YAKUORI_OFFLINE_MODEL="$MODEL" \
YAKUORI_OFFLINE_BACKEND=cuda \
YAKUORI_PULL_BINARY="$CUDA_BIN" \
YAKUORI_PULL_EVIDENCE="$E/task-7-cli" \
CGO_ENABLED=0 GOTOOLCHAIN=local \
go test -count=1 -tags cuda,offlinesmoke ./internal/cli \
  -run '^TestOfflineCLIMatrix$/^real-model$' -v
```

このGo fixtureがCLIの各childだけを観測し、CUDA指定時に限ってflagを自動付与します。`MODEL` は `qwen2.5-coder-0.5b-instruct-q4_k_m.gguf` の既存fixture（revision `ebb2015119c907b064c512bf053e945850b5875f`、SHA-256 `1d9614638d18024d0fbb36575a15f1302a3adf044df10345688ec4f6e1c4ff32`、491400064 bytes）、`CUDA_BIN` は `-tags cuda` で作ったCLIです。driver-free拒否matrixにはこの許可を適用せず、driverなしの結果を実GPU成功の代用にしません。

## ローカルmodelの登録

GGUFとPLaMo 3 checkpointはsourceから個人用の管理copyへ登録します。PLaMo 3 の GGUF はファイルを指定します。BF16 はディレクトリを指定し、tokenizer・template・license・分割を含む weights を一つの artifact へ封入します。[対応形式と取得手順](docs/plamo3.md)を参照してください。sourceは変更・削除せず、登録IDは一意で既存IDを置換できません。importだけでは選択されないため、使うIDを明示してください。`models verify` は管理copyの登録時SHA-256とsizeを照合し、Engineも実際のload snapshotを同じ登録SHA-256と照合します。CPU・CUDA・AMD は同じ登録 artifact の model・tokenizer を使います。

`models pull` は絶対HTTPS URLからGGUFを一度だけ取得します。`--id`・`--sha256`（64桁小文字hex）・`--size`（正のbyte数）・`--digest-source`（空白を不可とする出所の申告）をURLより前に置き、位置引数はURL一個です。URLはhost必須でuserinfo・fragmentは不可、redirectはHTTPSのみ・最大10要求、HTTPは200のみ、1回の取得は30分で打ち切ります。retryと中断resumeはなく、半端なstageは再接続せず消します。受信bytesの実測が期待size・期待SHA-256（Content-Lengthは補助情報であり受入れ根拠ではない）に一致し、そのstageがCPU loader・tokenizerに受理されてCloseできるときだけ登録します。`--digest-source` は出所を示す利用者の申告で、独立検証済みの配布保証としては扱えません。取得は自動Useせず、選択済みmodelも既存IDも変えません。取得前にstderrへ引用・エスケープした期待値を一度だけ出力し、この出力に失敗したら通信しません。通常の失敗とSIGINT/SIGTERM取消しは当該実行のstageだけを削除し、旧model・旧選択を保持します。commitがregistry renameを通した後は取消し・出力失敗でも巻き戻さず、登録済みであることを区別して報告します。SIGKILL等の残骸は `<Data>/models/.pull-*` に保持され、自動公開・自動削除はしません。

取得履歴はmodelと同じ `<Data>/models/<ID>/provenance.json` に `schema:1` で書かれます（`source_url`, `final_url`, `expected_sha256`, `expected_size_bytes`, `digest_source`、mode 0600）。初期URLと実際に200を返した `final_url` を区別するので、redirect後の実際の配布元まで追跡できます。ローカル `import` にはこのsidecarはなく、registry schemaと `models verify` のbyte identity照合は変わりません。

取得済みのPLaMo checkpoint directoryを登録・選択する例です。

```sh
./yakuori models import --id plamo3-08b ./models/plamo-3-translate-0.8b
./yakuori models use plamo3-08b
./yakuori models verify plamo3-08b
./yakuori doctor
./yakuori doctor --check-model --backend cpu
```

GGUF取得用の `models pull` は次の構文です。

```sh
./yakuori models pull --id fetched --sha256 <64桁小文字hex> --size <byte数> --digest-source <出所の申告> https://host.example/path/model.gguf
```

`import` はローカルFILEまたはPLaMo 3 checkpoint DIRECTORYを指定する構文で、`--id` は位置引数より前に置きます。CUDA確認にはLinux/amd64向け `-tags cuda` buildと実行時のNVIDIA driver (`libcuda.so.1`) が必要です。CUDAが利用できない場合は失敗し、CPUへ暗黙に切り替えません。通常の `doctor` は保存先と登録状態を確認します。`--check-model` は選択済みmodelをCPU（既定）または明示backendで開いて `Engine.Info` を出し、生成せず閉じます。設定contextは既存の4096 token候補で、実効値はEngineから報告します。registryに登録されたmodelの管理fileが欠落している場合、通常doctorは `[missing]` を表示します。管理copyのhash照合は `models verify ID` または `--check-model` で行います。

各XDG base directoryには `/yakuori` が追加され、相対または空のoverrideは既定値へ戻ります。

| 保存物 | Path | 用途 |
| --- | --- | --- |
| Config | `<Config>/config.json` | `{"schema":1,"selected_model":"plamo3-08b"}` |
| Registry | `<Data>/registry.json` | `{"schema":1,"models":{"plamo3-08b":{"sha256":"<64 lowercase hex>","size_bytes":1784258568}}}` |
| Managed models | `<Data>/models/<ID>/model.gguf` | IDごとのprivate managed copy |
| Provenance | `<Data>/models/<ID>/provenance.json` | `models pull` で取得したIDの取得履歴（schema 1 sidecar） |
| Registry lock | `<Data>/registry.lock` | import/use中の協調lock |
| TM | `<Data>/tm.sqlite` | translation memory |
| Load snapshots | `<Cache>/model-snapshots` | Engine load時に作成し、load完了時にunlinkするtransient snapshot |
| State | `<State>` | 現時点で保存物なし |

Private directoryはmode `0700`、Config/Registry/lockとmanaged `model.gguf` は `0600`、Engine snapshotは `0400` です。PLaMoのdirectory展開分にも別途一式分の一時容量が必要です。登録には管理copy分の保存容量が別途必要で、model読込み時はtransient snapshot分も必要です。hardlinkは使いません。たとえば既存の研究用modelが `$HOME/.cache/yakuori/models/` にあっても、それは外部source fileです。登録先の `<Data>/models/` やtransient用 `<Cache>/model-snapshots/` と混同せず、cache全体を削除しないでください。
provenance.json も `0600` です。取得中は `<Data>/models/.pull-*` に取得stage（model本体＋取得履歴）が加わり、CPU loaderでの検証時の容量peakは既存分＋取得stage＋load snapshotです。

modelを手動削除するときは、先にすべてのYakuori processを停止します。`models remove` commandはありません。削除するIDが現在の `selected_model` と一致するときだけconfig fileを取り除き、`<Data>/models/<ID>/` の中身（`model.gguf`、`models pull` で取得した場合は `provenance.json` も含む）を削除して、ID directoryが空なら取り除いてから、registry JSONのそのIDだけを削除します。他IDのentryは保持し、最後の1件を消す場合はschema 1の空 `models` objectを残します。registryだけ先に消すと未登録directoryが残るため、その状態を作らないでください。directoryに予期しないfileがある場合や、中断したimportでregistryにないdirectoryがある場合は自動削除せず、個別に内容を確認してください。source modelは残します。 `.pull-*` directoryは強制停止等で中断した取得の残骸として保持され、registryには登録されず、次の取得の実行でも残ります。不要になったら内容を確認の上で手動削除してください。

TMを消すときは別途全processを止め、`tm.sqlite.lock` と `tm.sqlite-journal` / `-wal` / `-shm` を含むSQLite sidecar、Recovery条件を[TM契約](docs/sqlite-feasibility.md)に従って確認します。未解決journalやrecovery errorがあるときはDBとsidecarを保持します。publicationのsource、output、run record、原文backupは利用者が指定したsource/output parentにあり、XDG model/TM storageとは別です。未復旧backupやpublication recordを先に消さず、復旧対象と他runのfilesを維持してください。

## SQLite feasibility

[SQLiteの調査記録と現在のTM契約](docs/sqlite-feasibility.md#current-core-tm-integration-16)に、明示的な `Create` / `Open` / `Recover`、scope・manifest照合、競合時停止と公開境界を記録しています。CLIはTM pathが存在しない場合だけ `Create` し、既存pathには `Open` を使います。Create失敗時のOpen fallbackも、CLIからの暗黙 `Recover` もありません。Btrfs上で既定の件数・入力byte上限のfixtureを検証済みですが、実modelの最大出力bytesと低速な対応filesystemの性能は未検証です。

## 公開準備と権利表示

Yakuoriの原著コード・文書は[MIT License](LICENSE)です。第三者のfixture・依存コード・モデルには各権利者の条件が適用され、MITへの変更を意味しません。研究用Rust oracleが依存するGPL-3.0-onlyのw3stringsは独立した別ツールで、本体CLIへリンクしません。[第三者通知](THIRD_PARTY_NOTICES.md)と[公開前チェック](docs/public-readiness.md)を参照してください。現時点では完成した翻訳アプリや検証済みreleaseを提供していません。
