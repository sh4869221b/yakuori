# Generic JSON v1と分割処理

## 正式な形式

基準スキーマは[YakuoriのJSON Schema](https://github.com/sh4869221b/yakuori/blob/main/internal/adapter/genericjson/schema-v1.json)。実際のGo Importはスキーマ以外の制約も検証する。[契約文書](https://github.com/sh4869221b/yakuori/blob/main/docs/generic-json-v1.md)。

```json
{"schema":"yakuori.generic-json","version":1,"source_language":"en","target_language":"ja","scope":{"game_namespace":"sample-game","artifact_namespace":"dialogue"},"units":[{"id":"inn-001","source":"Welcome, {name}!","protection":[{"start":9,"end":15,"kind":"placeholder","ordered":false}],"context":{"speaker":"innkeeper","scene":"inn"}}]}
```

`start`/`end` はデコード後の原文UTF-8 bytesの半開区間。`placeholder` は `ordered` 必須、`pair` を付けない。`open_tag` / `close_tag` は `ordered: true` と対応する非空の `pair` が必須。タグは入れ子の整合性、spanは昇順・非重複・文字境界、宣言リテラルは全出現が必要。順序依存の書式引数では `ordered: true` にする。

`context` には `speaker` と `scene` だけを入れる。不明な情報は省略し、`null` や未定義フィールドは入れない。原文をtrim・改行変換・Unicode正規化しない。IDは非空で一意の文字列。`translation` は任意入力項目だが、既存訳がそのまま受理されるとは限らない。出力では全unitに `translation` が存在する。空訳は空文字で存在し得るため欠落と区別する。

元バイナリ位置、長さ制限、クエスト、口調、訳者、根拠等は別sidecarやContext Packに置く。スキーマに任意フィールドを足さない。

## バッチ計画

現行の上限は[runtime](yakuori-runtime.md)参照。シリアライズして実際のbytes数を測る。空白を省いたUTF-8 JSONを使い、翻訳追加とJSONエスケープ分の余裕を取る。余裕は予測であり、成功を保証しない。1 unitが上限超過の場合、意味・制御構造を壊す機械的分割は禁止する。ゲームの正当な文単位が確認できる場合だけ再抽出する。それでも無理なら阻害要因として報告する。

1. まずアーティファクト全体の固定順序と安定IDを確定する。
2. 未翻訳のGeneric JSONなら `yakuori batch plan --help` と[分割契約](https://github.com/sh4869221b/yakuori/blob/main/docs/batch-plan.md)を確認し、`yakuori batch plan --reserve-bytes 128 source.json` で計画を確認する。計画元の上限は256 KiB、4,096件。各バッチで同じゲーム・artifact namespaceを使い、CLIとJSONを一致させる。
3. 計画JSONを非公開で保管する。元ファイルと各分割のSHA-256、順序、ID、原文のSHA-256を照合する。計画だけでは分割ファイルの出力や翻訳は行わない。
4. まず代表バッチ1件を実行して入出力上限・モデル・実際の公開先を確認。処理は既定で逐次。複数Yakuoriプロセスの同時実行はTMの競合やモデル切替の懸念があるため、対応・負荷を別途検証してから選ぶ。
5. 出力上限超過を確認した場合のみ、原因に対応した計画改訂を行う。成功済み出力を保持し、新しい分割の順序と入力を記録する。自動無限再試行やエラーの握りつぶしを行わない。
6. 全バッチが完了しても、全元IDの正確な対応を確認するまではMOD全体を確定しない。

W3Stringsはバイナリの任意分割をしない。上限に収まらない場合は正式な形式の分割／再結合が検証可能な外部経路、またはYakuori側の制限改善を別途検討する。専用形式の安全性を維持できない場合は停止する。

## 補助チェッカー

スキルの `scripts/check_generic.py` はPython標準ライブラリだけを使う読み取り専用の補助検査。実行環境にPythonがある場合、スキルのパスを指定して使う。YakuoriのGo検証・ゲーム固有検証の代替ではない。

```sh
python3 /path/to/yakuori-jp-localization/scripts/check_generic.py preflight ./batches/dialogue.json
python3 /path/to/yakuori-jp-localization/scripts/check_generic.py compare ./batches/dialogue.json ./translated/dialogue.json
```

`preflight` は既定の上限、JSONの重複キー・型・ID・UTF-8・保護spanの構造を確認する。`compare` は入出力の同じ制約、訳文の有無と空文字の対応、宣言リテラルの出現数と順序指定、ID順序・原文・保護・context等の保持を確認する。同じリテラルに順序指定が混在すると補助検査は曖昧なため拒否する。訳文の意味、ゲーム独自の保護、フォント、内部のTM状態までは検証しない。Yakuoriの正常終了と最終ゲーム形式の独立検証が別途必要。
