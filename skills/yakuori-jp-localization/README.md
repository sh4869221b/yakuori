# Yakuoriでゲームを日本語化する

Codexがゲーム別の調査、抽出、照合、再構築を行い、Yakuoriがローカル翻訳、保護の復元、検証、翻訳メモリ（TM）とファイル出力を担当します。[手順と停止条件](SKILL.md)を先に確認してください。

## 導入

Yakuoriのリポジトリ直下から、次の2か所のうち一方にフォルダー全体をコピーします。既存の同名スキルを上書きしません。[Codexのスキル配置規則](https://learn.chatgpt.com/docs/build-skills)に従い、対象プロジェクト内で `$yakuori-jp-localization` を呼び出します。表示されなければCodexを再起動してください。

```sh
dest="$HOME/.agents/skills"                 # ユーザー共通
# dest="/path/to/project/.agents/skills"   # リポジトリ単位ならこちらに置換
name=yakuori-jp-localization
mkdir -p "$dest" && mkdir "$dest/$name" && cp -R "skills/$name/." "$dest/$name/"
```

依頼例

```text
$yakuori-jp-localization
このMODの版と利用条件、テキスト形式、フォントを読み取り専用で調べてください。
許可済みの範囲を抽出し、無翻訳の往復を確認してから、選択済みのローカルモデルで
日本語化してください。原本の書き換え、外部送信、配布はしないでください。
```

## 合成データで一通り試す

以下はこのスキルのディレクトリからLinuxで実行します。Python 3の標準ライブラリだけで試せます。例のTSVはUTF-8、LF終端、ID・話者・場面・本文の4列です。本文は96バイト以内で、タブや改行を含められません。本文だけを翻訳し、`{name}` と `<b>`、`</b>` を保護します。これは専用のサンプル形式です。

```sh
set -eu
python3 -B -m unittest discover -s scripts
python3 -B scripts/demo.py sample
python3 -B scripts/check_generic.py preflight sample/source.json
python3 -B scripts/check_generic.py compare sample/source.json examples/translated-example.json
python3 -B scripts/demo.py sample --translated examples/translated-example.json
```

最初の `demo.py` は元TSVの無翻訳往復、抽出とmanifest作成を行います。2回目は元のSHA-256、順序、ID、原文と保護を照合し、`sample/dialogue-ja.tsv` を再構築して読み直します。訳例は手で作った合成データです。この確認では推論もTM登録も行いません。

## 選択済みモデルで試す

[実行条件と上限](references/yakuori-runtime.md)を確認します。YakuoriをPATHに置き、ext4またはBtrfs上の新規作業先を使います。CPUを選んだ例です。既存のTMを使わない試験では隔離したXDG各ディレクトリに、使用を許可されたモデルを登録して選択してください。

未登録の隔離環境では `yakuori models --help` を読み、ローカルの許可済みモデルで次の操作を行います。例のパスを実ファイルに置き換え、未使用のIDを使ってください。既に使用するモデルを選択済みなら、この段階は飛ばします。

```sh
yakuori models import --id plamo3-08b /path/to/model.gguf
yakuori models use plamo3-08b
yakuori models verify plamo3-08b
```

```sh
set -eu
yakuori --help
yakuori localize --help
yakuori doctor
yakuori doctor --check-model --backend cpu
python3 -B scripts/demo.py run
python3 -B scripts/check_generic.py preflight run/source.json
yakuori localize --format generic-json --source-language en --target-language ja \
  --game sample-game --artifact dialogue --backend cpu \
  --output run/translated.json run/source.json
python3 -B scripts/check_generic.py compare run/source.json run/translated.json
python3 -B scripts/demo.py run --translated run/translated.json
```

`sample` と `run` は既存ディレクトリを再利用しません。補助検査はゲーム固有の構文、意味品質、フォント、画面表示を保証しません。各IDで原文と出力を読み、対象ゲームでの確認範囲も別に報告します。モデル別の実測範囲は[PLaMoの記録](https://github.com/sh4869221b/yakuori/blob/main/docs/plamo3.md)を参照してください。

1,495バイトを超える元JSONや出力には、[複数バッチの手順](references/generic-json.md)を参照してください。同じTSVサンプルを2分割する[実行例](https://github.com/sh4869221b/yakuori/blob/main/docs/batch-plan.md)もあります。`demo.py` は同梱TSV専用です。

## 出典と権利

ゲームの調査・抽出・表示検証と配布の考え方は [higesho/jp-localization-skill](https://github.com/higesho/jp-localization-skill/tree/fbf7b3f4c28c12b8203755998f3becb8197afcf8)（[CC0 1.0](https://github.com/higesho/jp-localization-skill/blob/fbf7b3f4c28c12b8203755998f3becb8197afcf8/LICENSE)）を参考にしました。本スキルはYakuoriの[MITライセンス](https://github.com/sh4869221b/yakuori/blob/main/LICENSE)に従います。再配布時は著作権表示と許諾文を保持してください。実ゲームのデータ、第三者訳文、モデルやバイナリを含みません。
