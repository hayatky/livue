# LAN と Tailscale で視聴する

[README の手順](../README.md#セットアップ)で Livue を起動すると、LAN と Tailscale のどちらからも IPv4 アドレスで接続できます。標準の HTTP 接続には Python も追加の Compose ファイルも必要ありません。

## 接続先を制限する

Livue はログイン不要です。信頼できないネットワークにも接続している場合は、起動前に `.env` で待ち受け先を制限してください。ルーターのポート転送や Tailscale Funnel でインターネットに公開しないでください。

| 利用範囲 | `.env` の設定例 |
| --- | --- |
| すべての IPv4 インターフェース（既定） | `LIVUE_BIND_IP=0.0.0.0` |
| Livue を起動した端末だけ | `LIVUE_BIND_IP=127.0.0.1` |
| 指定した LAN アドレスだけ | `LIVUE_BIND_IP=192.168.1.20` |
| 指定した Tailscale アドレスだけ | `LIVUE_BIND_IP=100.90.80.70` |

`0.0.0.0` は待ち受け用の指定です。ブラウザでは `localhost`、`127.0.0.1`、LAN のプライベート IPv4 アドレス、または Tailscale の IPv4 アドレスを使います。標準構成では MagicDNS 名や独自ドメインは使えません。

待ち受け先を変えるときは `docker compose down` で停止し、`.env` を編集して `docker compose up -d` で起動します。ホストのファイアウォールと Tailscale のアクセス制御では、必要な端末から画面用の TCP 18080 と WebRTC 用の UDP 8189 に接続できるようにしてください。待ち受け先の指定だけでは接続元の端末を制限できません。

## 旧構成からの移行

以前の標準構成はローカル接続専用でした。公開範囲を維持する場合は、更新後の起動前に `LIVUE_BIND_IP=127.0.0.1` を設定します。

`compose.lan.yaml` と `scripts/tailnet.py` も引き続き使用できます。標準構成に移行する場合は、先に旧構成を停止します。

- LAN 専用の場合は `docker compose -f compose.yaml -f compose.lan.yaml down` を実行します。LAN のみに限定するには `.env` の `LIVUE_LAN_IP` を `LIVUE_BIND_IP` に変更します。
- 生成した設定を使っている場合は `docker compose --env-file /dev/null -f compose.remote.json down` を実行します。`.env` に `MIRAKURUN_URL` と必要な設定を記入します。

移行後は `docker compose up -d --build` で更新したアプリをビルドして起動します。

## Tailscale Serve や複数の待ち受けアドレスを使う場合

以下は、Tailscale Serve で HTTPS を使う場合や、LAN と Tailscale の 2 つのアドレスだけで待ち受けたい場合の手順です。Docker Compose 2.24.4 以降と Python 3.9 以降が必要です。別の構成で起動している場合は先に停止してください。

### 設定ファイルを生成する

`scripts/tailnet.py` を使い、公開アドレスを限定した Compose 設定（`compose.remote.json`）を生成します。スクリプトは設定を検証して JSON を出力するだけで、コンテナの起動は行いません。

リポジトリのルートディレクトリで、用途に応じたコマンドを実行してください。受信サーバーの URL は自宅の環境に合わせて書き換えます（`--mirakurun-url` を省略するとテスト映像モードになります）。

#### Tailscale だけで視聴する（従来の HTTP 構成）

```sh
TV_IP=$(tailscale ip -4) &&
python3 scripts/tailnet.py --http-ip "$TV_IP" \
  --mirakurun-url http://192.168.1.10:40772 > compose.remote.json
```

#### Tailscale と自宅 LAN を併用する

`--lan-ip` に Livue ホストのプライベート IPv4 アドレスを追加します。

```sh
TV_IP=$(tailscale ip -4) &&
python3 scripts/tailnet.py --http-ip "$TV_IP" --lan-ip 192.168.1.20 \
  --mirakurun-url http://192.168.1.10:40772 > compose.remote.json
```

### 主なオプションと注意点

| オプション | 説明 |
| --- | --- |
| `--http-ip <IP>` | Tailscale IPv4 での直接 HTTP 待ち受け（ポート `18080`）。`--ip`・`--origin` とは併用不可 |
| `--ip <IP>` | Tailscale Serve（HTTPS）利用時の Tailscale IPv4。`--origin` とセットで指定 |
| `--origin <URL>` | Tailscale Serve で公開する HTTPS オリジン（例: `https://tv.example.ts.net`） |
| `--lan-ip <IP>` | 併用する LAN のプライベート IPv4 アドレス（RFC 1918 のみ） |
| `--mirakurun-url <URL>` | 受信サーバーの URL。省略時はテスト映像モード |
| `--codec <値>` | ブラウザに保存済み設定がない場合の初期コーデック（`h264` / `h265` / `av1`、既定は `h264`） |

- `scripts/tailnet.py` は `.env` を読み込みません。待ち受けポートは TCP `18080`・UDP `8189` に固定されます。
- `--mirakurun-url` には認証情報、パス（`/api` 等）、クエリ、末尾の `/` を含めないでください。
- 生成した `compose.remote.json` にはホストの絶対パスや IP アドレスが含まれます。Git へのコミットや外部への共有は避けてください。
- IP アドレスやソースコードの配置場所を変更するときは、稼働中の構成を停止してから `compose.remote.json` を再生成します。

### 起動と停止

`.env` の設定が意図せず混入するのを防ぐため、`--env-file /dev/null` を付けて操作します。

```sh
docker compose --env-file /dev/null -f compose.remote.json up -d --build
docker compose --env-file /dev/null -f compose.remote.json ps
```

視聴端末のブラウザで `http://<サーバーのTailscale IPv4>:18080/` を開きます。`--lan-ip` も指定した場合は、LAN 側の IP アドレスからも同じポートで視聴できます。

画面は表示されるのに映像が届かない場合は、UDP `8189` の到達性と、指定した IP アドレスがサーバーの実際のアドレスと一致しているか確認してください。ログは次のコマンドで確認できます。

```sh
docker compose --env-file /dev/null -f compose.remote.json logs --tail 50 app media
```

停止するときは次を実行します。

```sh
docker compose --env-file /dev/null -f compose.remote.json down
```

### Tailscale Serve（HTTPS）を利用する場合

すでに Tailscale Serve で HTTPS を公開する運用を行っている場合は、`--http-ip` の代わりに `--ip` と `--origin` を指定します（`--lan-ip` を併用することもできます）。`--origin` には `https://<マシン名>.<Tailnet名>.ts.net` の形式で、末尾に `/` を付けずに指定してください。

```sh
TV_IP=$(tailscale ip -4) &&
python3 scripts/tailnet.py --ip "$TV_IP" --origin https://tv.example.ts.net \
  --mirakurun-url http://192.168.1.10:40772 > compose.remote.json
```

この構成の動作は次のとおりです。

- 画面と API はホストの `127.0.0.1:18080` のみで待ち受けます（`--lan-ip` を併用した場合は LAN 側も待ち受けます）。
- Tailscale Serve から `http://127.0.0.1:18080` へ転送し、ブラウザの `Host` ヘッダーを保持してください。Livue は `Host` と `Origin` が `--origin` と一致するリクエストのみ許可します。
- 映像と音声の WebRTC 通信は引き続き Tailscale IPv4 の UDP `8189` を使います。
- `scripts/tailnet.py` は Tailscale Serve 自体の設定は変更しません。
