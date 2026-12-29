# 開発と不具合報告

## 不具合の報告

GitHub Issues に OS、CPU、Docker Compose のバージョン、受信サーバーの種類とバージョン、ブラウザ、接続方法、画質、再現手順、期待した結果と実際の結果を記載してください。テスト映像でも再現するかどうかが分かると切り分けに役立ちます。

IP アドレス、ホスト名、認証情報、セッション ID は伏せてください。生成した Compose ファイル、放送データ、視聴画面の録画は添付しないでください。

## ローカルでの確認

Go 1.24 以上、Node.js 24 以上、Python 3.9 以上、Docker Compose 2.24.4 以上を使用します。チューナーなしで実行できます。

```sh
go vet ./...
go test -race ./...
npm --prefix ui ci
npm --prefix ui test
npm --prefix ui run build
python3 -B scripts/test_tailnet.py
docker compose config -q
```

フロントエンドは Vue 3 の単一ファイルコンポーネントで実装しています。Vite が生成する `ui/dist/` は Git 管理の対象外です。Docker ではビルド時に自動生成します。Go を直接起動する場合は上記のビルドを済ませてから、リポジトリのルートで `go run ./cmd/livue` を実行してください。再生には別途 MediaMTX と FFmpeg が必要です。

[README のテスト映像](README.md#チューナーなしで試す)で選局、音声、設定の保存、停止を確認してください。実放送での確認結果は、疑似入力での結果と分けて記載します。

## 構成

- `cmd/livue/` で受信サーバーへの接続、FFmpeg の起動、視聴セッション、WebRTC の接続処理を管理します。
- `ui/src/` に Vue コンポーネント、再生状態を管理する `usePlayback.js`、WebRTC を制御する `player.js` があります。
- `ui/` に Tailwind CSS の入力とビルド設定があります。
- `scripts/tailnet.py` は公開アドレスを限定した Compose 設定を生成します。コンテナの起動は行いません。

## ソース配布物の作成

`python3 scripts/release.py` で、指定したファイルだけを `dist/livue-0.1.0.zip` に収録します。ファイルを追加した場合はスクリプトの一覧を更新し、展開したディレクトリからもビルドを確認してください。
