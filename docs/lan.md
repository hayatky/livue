# LAN と Tailscale で視聴する

自宅の LAN だけで視聴する場合は、[README の LAN 構成](../README.md#自宅のスマートフォンやタブレットで視聴する) が手軽です。このページでは、外出先から Tailscale 経由で視聴する方法と、LAN 視聴を併用する方法を説明します。

## 準備

1. サーバーに Docker Compose 2.24.4 以降と Python 3.9 以降を用意します（Python の追加パッケージは不要です）。
2. サーバーと視聴端末を同じ Tailnet に接続します。
3. 視聴端末からサーバーの Tailscale IPv4 アドレス宛てに、TCP `18080` と UDP `8189` の両方が到達できることを確認します。
4. 別の構成で Livue を起動している場合は、先に対応する `down` コマンドで停止してください。また、生成する設定は Compose プロジェクト名 `livue-tailnet` を使うため、同名の別プロジェクトが稼働していないことを確認します。

> [!WARNING]
> **Livue にはログイン機能がありません。** 指定したアドレスへ接続できる端末はすべて視聴・選局できます。
> - Tailscale 経由の通信は Tailscale が暗号化します。LAN 側の画面・API は HTTP です。
> - ルーターのポート転送や Tailscale Funnel を使ってインターネットへ公開しないでください。

## 設定ファイルを生成する

`scripts/tailnet.py` を使い、公開アドレスを限定した Compose 設定（`compose.remote.json`）を生成します。スクリプトは設定を検証して JSON を出力するだけで、コンテナの起動は行いません。

リポジトリのルートディレクトリで、用途に応じたコマンドを実行してください。受信サーバーの URL は自宅の環境に合わせて書き換えます（`--mirakurun-url` を省略するとテスト映像モードになります）。

### Tailscale だけで視聴する（HTTP）

```sh
TV_IP=$(tailscale ip -4) &&
python3 scripts/tailnet.py --http-ip "$TV_IP" \
  --mirakurun-url http://192.168.1.10:40772 > compose.remote.json
```

### Tailscale と自宅 LAN を併用する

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

## 起動と停止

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

## Tailscale Serve（HTTPS）を利用する場合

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
