# 非特権ユーザー・別マウント検証の実行

GitHub Actions の `non-root-filesystems` ジョブと同じ実行入口をローカルでも使えるようにしています。テスト対象・合格条件・ログ名はこれまでの CI と同じです。既存のコンテナー内ネットワーク遮断と、非特権ユーザー、読み取り専用ソース、ホスト上の ext4/Btrfs と独立した tmpfs を維持します。新しいコンテナー依存は導入していません。

## 前提と全検証

Linux、非rootユーザーで Docker を操作できること、Bash・Python 3・GNU coreutils・findmnt・tar、証跡ディレクトリが ext4 または Btrfs 上にあることが前提です。最初のイメージ作成時には、既存の `ci/publication.Dockerfile` が固定済みの Go と依存関係を取得するためネットワークが必要です。実際の検証はネットワークなしで実行します。イメージ内の Go とモジュール/ビルド用キャッシュを使用するので、ホストの Go は不要です。

リポジトリのルートで実行します。

```sh
python3 -B ci/test-publication-probes.py
docker build --progress=plain -t yakuori-publication-probe -f ci/publication.Dockerfile .
bash ci/run-publication-probes.sh "$HOME/yakuori-publication-evidence"
```

証跡先は毎回新しい（または空の）ディレクトリを指定してください。既存の診断情報を上書きしません。PATH や `TMPDIR` を上書きして適格ファイルシステムを偽装しないでください。

## 個別の診断実行

```sh
# 故障注入、オフライン推論、CLI終了コード、翻訳メモリ、復旧・公開障害
bash ci/run-publication-probes.sh "$HOME/yakuori-publication-faults" faults

# 並行処理、ファイルシステムの安全性、上書き防止、別マウント
bash ci/run-publication-probes.sh "$HOME/yakuori-publication-filesystems" filesystems

# 独立した期待テスト名の一覧だけを生成（Go/Docker不要）
sh ci/publication-probe-names.sh "$HOME/yakuori-publication-names"
```

個別実行は原因調査用です。必須 CI は引き続き `all` を使い、対象全件を実行します。実際のGPU検証を代替するものではありません。

## 責務と証跡

- `run-publication-probes.sh`: ホスト上の証跡ディレクトリとキャッシュを準備し、既存イメージを非root・ネットワークなしで起動。
- `publication-probes.sh`: コンテナー内のファイルシステム・権限検証とテストバイナリ生成を実行し、二つの検証グループを順番に呼び出す。
- `publication-probe-names.sh`: 合格に必要なテスト名の独立した期待値（一部の名前は実行グループ側で生成）。Go テストソースや観測ログから期待値を作らない。
- `publication-probe-common.sh`: 個々のテストのログを保存して成功/失敗時に標準出力へ表示し、`check-test-events.py` で期待名と RUN/PASS を照合する。未実行・SKIP・不正な出力は成功扱いしない。
- `publication-probe-faults.sh`: 既存のオフライン追跡、翻訳メモリ、故障注入、公開・CLIの復旧検証。
- `publication-probe-filesystems.sh`: 並行/競合・ファイルシステム検証、tmpfs での正例の意図的な失敗、実際の異なるマウント、arm64クロスビルド。意図的失敗は型付き拒否と PASS/SKIP 不在を確認して判定する。

`*.log`、`names/`、`pipeline-evidence/`、`offline95/` は指定した証跡ディレクトリに残ります。失敗時も該当ログを確認してください。従来と同様に、CI の `offline-pipeline-evidence` アーティファクトは成功・失敗に関わらず回収対象です。GitHub Actions の必須ジョブ名、条件、タイムアウト、その他のレーンは変更していません。
