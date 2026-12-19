# 第二ゲームの形式比較と往復試験（#26）

**The Battle for Wesnoth 1.18.5 のアドオン用翻訳カタログを選んだ。** 既存の [Generic JSON v1](../generic-json-v1.md) と外部の変換手順で、合成のPOを無変更で往復できた。英日翻訳後は、既訳1件を含む9キーをMOから独立に読み取った。次の実装単位はこのゲームの単数形POの外部変換器に限定する。共通Core、製品CLI、通常のビルド依存には変更を加えない。

## 選定と利用範囲

基準日は2026-12-19。[Witcher 3 の実績](../evidence/acceptance/plamo-08b-webgpu-2026-12-19.md)を受け、資料が固定できること、権利の確認できる自作素材で往復を再現できること、書き手と別の実装で読めること、W3とは異なるIDと保存則が現れることを重視した。

| 候補 | 固定した一次資料 | 判断 |
| --- | --- | --- |
| The Battle for Wesnoth 1.18.5 | [POからMOへのビルド](https://github.com/wesnoth/wesnoth/blob/7a60ccb925afadc8ae7d4f47891f5ab329786da8/po/CMakeLists.txt#L270-L287)、[ドメイン検索とヒント処理](https://github.com/wesnoth/wesnoth/blob/7a60ccb925afadc8ae7d4f47891f5ab329786da8/src/gettext.cpp#L425-L445)、[翻訳ガイドの固定版](https://wiki.wesnoth.org/index.php?title=GettextForTranslators&oldid=74874) | テキストのキー、話者等を示す表示外のヒント、変数、マークアップ、別形式へのコンパイルを試せる。手元にGNU gettextと[PythonのMOリーダー](https://docs.python.org/3/library/gettext.html#gettext.GNUTranslations)がある。 |
| Luanti 5.12.0 の `.tr` 形式を使うゲーム | [エンジンの読取り](https://github.com/luanti-org/luanti/blob/8f0838506a83c108ff85f18050ced4f00a51950b/src/translation.cpp#L100-L195) | textdomainや `@` による区切り・改行の扱いを比べられる。今回は対象ゲームと独立した `.tr` 読取り手段の組合せまで確定していない。 |

ここでの選択は形式の検証用である。アドオンを想定した `wesnoth-Yakuori_Trial` は架空のドメイン。対象は [自作の ja.po](../../research/wesnoth/testdata/ja.po) のみで、コメント中のファイル名、英日テキストとも自作、リポジトリのMITライセンスに従う。原ゲーム、実アドオン、第三者の既訳、モデル、フォントは含めない。参照した[上流のライセンス](https://github.com/wesnoth/wesnoth/blob/7a60ccb925afadc8ae7d4f47891f5ab329786da8/README.md#license)と他のアドオンの利用条件は別に確認する。実物の利用権、配布、インストールの許可をこの結果から推定しない。

## 具体的な二形式で必要だったもの

| 観点 | [W3Strings v162](../w3strings-adapter.md) | 今回のWesnoth PO / MO |
| --- | --- | --- |
| 同一性 | 復号後のuint32 IDと、複数のキーが指し得る関係を保持 | ドメインと完全な `msgid` で検索。同じ表示文でも `camp^Rest` と `inn^Rest` は別キー。`^` までのヒントを訳文に入れない。 |
| 言語・表現 | バイナリ内のen / jp、UTF-16の長さと終端、暗号化された本文 | 作品内の英語キーを残し、jaのヘッダとUTF-8の `msgstr` を使う。`$name\|` は終端の縦棒も含めて保護。`<b>` と `</b>` は対にする。 |
| 変更可能箇所 | 日本語本文、言語に従う符号化、長さと派生する位置情報 | 元の空の訳文欄だけ。ヘッダ、改行、コメント、位置参照、キーの綴り・順番、既訳を保持。コンパイル時は未訳とコメントの省略や並べ替えがある。 |
| 無変更の証拠 | jp→jpは同一バイト列。en→jpでは言語や符号化の規定差分が生じる | ja.poは無変更でバイト一致。MOでは検索可能なキーと値を検証し、POのコメントや順番を要求しない。 |
| 検証と公開 | 専用Adapterの `Observe` で実stageを再読し、TM確定前に検証。独立読取りには別のw3strings実装を使う | Yakuoriが検証・公開するのは分割JSONと統合JSON。外部でPOを再構築し、GNU `msgfmt --check` とPythonの独立読取りを行う。ゲームへの公開は行わない。 |

**共通化できるのは既存の契約まで。** 元スナップショットの同一性、スコープ付きの安定ID、原文・言語・保護範囲、全対象への一対一の対応、許可した差分、実出力の再読が両方で必要だった。[unit、profileとTM](../source-profile-identity.md) および [Manifest](../../internal/artifact/manifest.go) の考え方を使う。W3のキー表・物理配置や、Wesnothのヒント・変数文法・コンパイル規則を共通APIに持ち込む根拠はない。外部の調査用manifestはCoreの受理済み翻訳や公開許可を表さない。

## 試験用の変換と停止条件

[調査用コード](../../research/wesnoth/probe.py) はSHA-256を固定した1ファイル専用。汎用POパーサーではない。

1. ヘッダ以外は単一行の `msgid` と `msgstr`、限定したコメントのみを扱う。ヘッダを除き9キー。解析して組み直したデータと原文をバイト比較する。既訳の `menu^Cancel` は最初から最後まで対象外。空訳の8件だけを渡す。
2. `game_namespace=wesnoth-1.18.5`、artifactにはドメイン、ja、形式版、PO全体のSHA-256を含める。unit IDは完全な `msgid` のUTF-8のSHA-256。ヒントを取り除いた表示文のUTF-8バイト位置で保護する。`Café: $name|` の変数は半開区間 `[7,13)`。表示順をIDに使わない。
3. 専用の作業先に `wesnoth-catalog-trial/v1` としてドメイン、PO・ヘッダ・抽出JSONのダイジェスト、原順のキーのダイジェストと既訳の区別を保存。`batch plan` で元JSONと分割を、`batch run` と `batch verify` で選択モデル、プロファイル、TMと出力を照合する。各コマンドの成功と全分割の `state=published`、元の入力とmanifest、検証前後の結果の一致を必要とする。
4. 既存の [構造チェッカー](../../skills/yakuori-jp-localization/scripts/check_generic.py) でスコープ、順番、ID、原文、保護、訳欄を照合する。変数、終端、タグの欠落・追加や未対応の制御を拒否する。元レコードにIDで戻し、再読したPOとMOを照合。Pythonの `GNUTranslations` では未収録のキーに原文を返す場合があるため、実際に入ったキー集合も比較する。試験ではCPythonの内部属性 `_catalog` を使う。
5. 作業先の `staged` は検証用の候補。エラー時には使用しない。外部再構築の失敗でも既存のTM確定行や公開済みJSONは消さない。`batch` の分割ごとに確定する境界と、単一のW3ファイルの確定境界を混同しない。

未対応は複数形、`msgctxt`、fuzzy / obsolete、複数行、複雑なWML式、別種のタグ、既訳更新。これらを勝手に平文化しない。アドオン全体の検索パス、フォント、改行・禁則、画面上の操作、ゲーム起動・進行・保存・読込み、配布は未検証。

## 結果と採否

[main ccf4f896](https://github.com/sh4869221b/yakuori/commit/ccf4f8962387c5da5c8fdb10329ed277a00c8491) からビルド。Linux amd64、Btrfs、Go 1.27.5、CGO無効、GNU gettext-tools 1.0、CPython 3.14.10。Ryzen 7 9700X、Radeon RX 9070 XT、RADV GFX1201（非適合の試験用警告あり）、ROCm 10.2。翻訳は[固定PLaMo 3 Translate 0.8B Q4_K_M](../evidence/pfml-context-145.md) `plamo3-08b`、SHA-256 `70891ec70dc7ab4205745a38307867c2881b99239f20327927633abfe4bc9ec6`。通常ビルドのen→jaで、参照文脈、用語集、外部APIは使わない。作品内の識別用ヒントはモデルに渡していない。

| backend | 検証した経路 | batchのprofile SHA-256 |
| --- | --- | --- |
| WebGPU | `vulkan-resident`、`yakuori/vulkan-v1` | `f0e7774c860ab253e83eec5cd7d32662af738f58ecdc74a2aafb26b793e323db` |
| ROCm | `rocm-resident`、`yakuori/rocm-v3` | `743f24614be19355dfc18ed2e26af0a2d6edc778273ed0271bfba5520fca2275` |
| CPU | 明示CPU、`yakuori/native-v1` | `96afc9570764d9b0c5491afa69649f6de145bf0c040c7e212820d4f379d1d09e` |

- **無翻訳往復に合格**。元POは1,109 bytes、9キー。抽出後に組み直したPOと元POは完全一致し、両方から作ったMOも395 bytesで一致した。未訳8件は元のMOに入らず、既訳1件とヘッダのみを収録。
- **形式と再構築に合格**。各backendで元JSON 1,370 bytesを4件ずつ2分割。入力813 / 821 bytes、出力966 / 1,007 bytes。`run` と `verify` はともに2/2で `published`。統合JSONは1,709 bytes。PO 1,312 bytes、MO 925 bytes。3経路とも同一の結果。既訳1件を含む9キーを照合した。WebGPUのMOではさらにGNU `msgunfmt` から再コンパイルして完全一致し、独立した `gettext` コマンドでも専用ドメインの9件を日本語で引けた。
- **負例は想定どおり拒否**。[回帰試験](../../research/wesnoth/test_probe.py) で重複、欠落、入れ替え、原文・スコープ違い、不正UTF-8、対応外のPO、変数やタグの欠落・追加・順序違い、終了コード0でも未完了の分割や検証中の値変更を確認。通常CIは自作fixtureとPython標準ライブラリによる検査のみ。GNU gettext とモデルを使う試験は別に実行した。

| データ | SHA-256 |
| --- | --- |
| 元POと無翻訳PO | `891c11a1bd4820dff8e6f7978896bb110cac3a9ec7409bb293ffc623439e3bc8` |
| 抽出JSON | `5ee45a4153ca745214838b4083f7452fa1111c177f8e77700c011af409db7887` |
| 統合JSON | `7ac615442da846ed2094271b1b0dabee934d1c5e4e02d3227dec54ce894c5517` |
| 再構築PO | `b278fd44245a437d19a408a957304168ae0c0032778e03b29fc5a7e8abadf219` |
| 再構築MO | `97a8ffe85bc935f4b3c40d4afcd530fc5a0ab8d6c1ad3c94fc2e713b43fd4d3b` |

### 意味確認 `wesnoth-catalog-trial/v1`

Astra 6.3（`gpt-6.3-astra`）が2026-12-19に合成8件の原文と3経路の訳を直接読んだ。経路名を隠して並べ替え、逆順でも照合した。全件同文のため優劣はつけていない。各経路8/8件が合成の表示文として意味を保持し、未評価0件、重大な誤訳・追加・省略なし。実MODは0件。既訳は人工の保持検査用1件で、採点の分母に含めない。人手評価とゲーム画面での判定は行っていない。IDは先頭10桁を記す。

| ID | 原文の識別 | 出力 | 判断の根拠 |
| --- | --- | --- | --- |
| `ef8fc2382d` | camp の Rest | 休息 | 野営地で休む操作の短い見出しとして自然。 |
| `3a6f92d086` | inn の Rest | 休息 | 宿の操作にも使える。別IDの扱いを維持した。 |
| `77b9740b09` | 太字の Open | `<b>開く</b>` | 動作と強調範囲が合う。 |
| `9b36218ca3` | If the lamp is red, do not open the gate. | ランプが赤ければ、門を開けてはいけない。 | 赤い時という条件、禁止、対象を保持。 |
| `e64943d378` | Wait here for 3 minutes. | ここで3分待って。 | 場所と時間を保つ。口調の指定はない。 |
| `994edf58b6` | Welcome と名前変数 | ようこそ、`$name\|`さん！ | 名前と終端が残り、「さん」は歓迎の呼びかけとして自然。 |
| `0e2326922a` | Café と名前変数 | カフェ：`$name\|` | 名称のラベルを保ち、変数を分断していない。 |
| `07bfa9f5f4` | Press "Start". | 「スタート」を押してください。 | 操作の意味と引用を保持。製品上のキー表記との一致は未確認。 |

### 次の1 PR

**Wesnothの単数形PO外部変換器を、個別に許諾を確認した1ドメインで検証する。** まず対象版と出典、対象ファイルと既訳の利用条件、無変更往復の合格をそろえる。現状の固定fixture専用処理は任意のPOに開放しない。実形式での引用・継続行や状態フラグを扱える読取りを選び、原ファイル全体と対象ごとの対応、変えない領域、出力上限を保存する。未対応レコード、欠落、重複、資料の取り違え、キー付き訳の誤交換、未確認の上書きは停止条件とする。既訳と訳文を含む全件を独立リーダーで再確認し、実画面の表示試験までを別の検証段階として残す。

## 再現

通常のCIにゲームやモデルは不要。以下はリポジトリ直下で行う。`TMPDIR` にBtrfsまたはext4上の書き込み可能な親を指定し、`scratch` をその下に新設する。無翻訳の往復と実機試験にはGNU gettext-toolsが必要になる。

```sh
set -eu
umask 077
scratch=$(mktemp -d "$TMPDIR/wesnoth.XXXXXXXX")
export TMPDIR="$scratch"
python3 -B -m unittest discover -s research/wesnoth
python3 -B research/wesnoth/probe.py "$scratch/before"
cmp research/wesnoth/testdata/ja.po "$scratch/before/noop.po"
msgfmt --check -o "$scratch/original.mo" research/wesnoth/testdata/ja.po
cmp "$scratch/original.mo" "$scratch/before/noop.mo"
```

実機試験では `scratch` を維持し、`YAKUORI_PLAMO_MODEL` に上記GGUFのローカルパスを設定する。通常の設定とTMを使わないようにXDGの作業先も分離する。下記は対応する両GPU経路を使えるメインPCの例。対応しないbackendを実行対象に含めない。

```sh
export CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=off
export XDG_DATA_HOME="$scratch/data" XDG_CONFIG_HOME="$scratch/config"
export XDG_STATE_HOME="$scratch/state" XDG_CACHE_HOME="$scratch/cache"
export VK_DRIVER_FILES=/usr/share/vulkan/icd.d/radeon_icd.json
cli="$scratch/yakuori"
go build -tags gpu,rocm -o "$cli" ./cmd/yakuori
"$cli" models import --id plamo3-08b "$YAKUORI_PLAMO_MODEL"
"$cli" models use plamo3-08b
"$cli" models verify plamo3-08b
for backend in webgpu rocm cpu; do
  "$cli" doctor --check-model --backend "$backend"
  work="$scratch/$backend"
  python3 -B research/wesnoth/probe.py "$work" --yakuori "$cli" --backend "$backend"
  python3 -B skills/yakuori-jp-localization/scripts/check_generic.py compare-batch \
    "$work/source.json" "$work/translated.json"
  msgcmp --no-fuzzy-matching "$work/staged/ja.po" research/wesnoth/testdata/ja.po
  msgcmp --no-fuzzy-matching --use-untranslated research/wesnoth/testdata/ja.po "$work/staged/ja.po"
done
mo="$scratch/webgpu/staged/wesnoth-Yakuori_Trial.mo"
msgunfmt --no-wrap "$mo" >"$scratch/reread.po"
msgfmt --check -o "$scratch/recompiled.mo" "$scratch/reread.po"
cmp "$mo" "$scratch/recompiled.mo"
```

スクリプトの `--yakuori` と `--backend` を指定した時だけ、既存の `batch plan`、`batch run`、`batch verify` を予約128 bytesで呼び出す。新しい作業先を指定し、失敗時の記録は残す。実物に対する公開・インストール手順は含まない。
