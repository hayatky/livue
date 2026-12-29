# 開発と不具合報告

Livue のローカル開発、テスト実行、fork しての改善、不具合報告の手順をまとめています。システム構成やファイルごとの改修ポイントについては、[アーキテクチャと改造ガイド](docs/architecture.md) をあわせて参照してください。

## 開発に必要な環境

以下のツールを使用します。すべての自動テストおよびテスト映像での動作確認は、チューナーなしで行えます。

- Go 1.24 以上（Docker ビルドおよび CI では Go 1.26 を使用）
- Node.js 24 以上（npm 付属）
- Python 3.9 以上（標準ライブラリのみ使用）
- Docker Engine / Docker Compose 2.24.4 以上

## ローカルでの動作確認

### 方法 1: Docker Compose で確認する（推奨）

本番と同じ環境で手早く変更を確認できます。

```sh
LIVUE_BIND_IP=127.0.0.1 MIRAKURUN_URL='' docker compose up -d --build
```

ブラウザで `http://127.0.0.1:18080/` を開いて動作を確認し、終了時は `docker compose down` で停止します。

### 方法 2: ホスト上で Go を直接起動して開発する

Go コードを頻繁に書き換える場合は、コンテナを再ビルドせずにホスト上で直接起動できます。再生まで試すには、ホストに **FFmpeg** と **MediaMTX**（`bluenviron/mediamtx` 相当）が必要です。

1. フロントエンドをビルドして `ui/dist/` を生成します（`ui/dist/` は Git 管理外で、Go サーバーが静的ファイルとして配信します）。
   ```sh
   npm --prefix ui ci
   npm --prefix ui run build
   ```
   ※ `ui/package.json` には開発サーバー用の `dev` スクリプトはありません。UI を編集しながら確認したい場合は、`npx --prefix ui vite build --watch` で `ui/dist/` を自動再生成すると便利です。
2. 別ターミナルで、リポジトリルートの `mediamtx.yml` を使って MediaMTX を起動します。
   ```sh
   MTX_WEBRTCLOCALUDPADDRESS=:8189 mediamtx mediamtx.yml
   ```
3. リポジトリのルートディレクトリで Go サーバーを起動します（`MIRAKURUN_URL` を未指定にするとテスト映像モードになります）。
   ```sh
   go run ./cmd/livue
   ```
4. ブラウザで **`http://127.0.0.1:8080/`** を開きます。
   - Docker 構成ではポート転送により `18080` を使いますが、Go を直接起動した場合の待ち受けポートは `:8080` です。

## テストと検証

変更後は、CI（`.github/workflows/ci.yml`）と同等のチェックをローカルで実行して確認してください。

```sh
# Go の静的解析と競合検出付きテスト
go vet ./...
go test -race ./...

# フロントエンドの依存導入・テスト・ビルド
npm --prefix ui ci
npm --prefix ui test
npm --prefix ui run build

# Tailscale スクリプトと Compose 設定の検証
python3 -B scripts/test_tailnet.py
docker compose config -q
docker compose -f compose.yaml -f compose.ipv6.yaml config -q
```

### 手動・スモークテストの目安

- **画面での確認**: [README の「チューナーなしで試す」](README.md#チューナーなしで試す) の手順で起動し、選局（テスト映像 A / B の往復）、音声オン/オフ、再生設定の変更と保存、停止を確認してください。
- **API のスモークテスト（チューナーなし）**: Docker で起動した状態で、以下を実行すると局取得〜配信準備完了〜終了までをコマンドラインから確認できます（`jq` が必要です）。
  ```sh
  curl -fsS http://127.0.0.1:18080/api/channels | jq -e 'length == 2'
  id=$(curl -fsS -H 'Origin: http://127.0.0.1:18080' -H 'Content-Type: application/json' -d '{"serviceId":1}' http://127.0.0.1:18080/api/sessions | jq -er .id)
  curl -fsS "http://127.0.0.1:18080/api/sessions/$id?wait=ready" | jq -e '.state == "ready"'
  curl -fsS -X DELETE -H 'Origin: http://127.0.0.1:18080' "http://127.0.0.1:18080/api/sessions/$id"
  ```
- 実放送（Mirakurun / mirakc）で確認した結果は、疑似入力（テスト映像）での確認結果と分けて記載してください。

## ソース配布物の作成

次のコマンドで、Git 履歴を含まないソースアーカイブ `dist/livue-0.1.0.zip` を作成できます。

```sh
python3 scripts/release.py
```

収録ファイルは `scripts/release.py` 内の `FILES` に明示的に列挙されています。ファイルを追加・削除・リネームした場合は `FILES` を更新し、展開したディレクトリからもビルドと起動が通ることを確認してください。

## 不具合の報告

不具合を見つけた場合は、GitHub Issues に以下の情報を添えて報告してください。テスト映像モードでも再現するかどうかが分かると、原因の切り分けに役立ちます。

- OS、CPU、Docker Compose のバージョン
- 受信サーバーの種類とバージョン（Mirakurun / mirakc、またはテスト映像）
- 使用ブラウザと接続方法（ローカル / LAN / Tailscale / Tailscale Serve）
- 再生設定（解像度・コーデック・ビットレート）
- 再現手順、期待した動作、実際に起きた現象

> [!CAUTION]
> プライバシーおよび権利保護のため、次の情報は記載・添付しないでください。
> - IP アドレス、ホスト名、認証情報、セッション ID（ログを貼る前に伏せてください）
> - `scripts/tailnet.py` で生成した `compose.remote.json` などの Compose ファイル
> - 放送データや視聴画面の録画・スクリーンショット（実放送が映っているもの）
