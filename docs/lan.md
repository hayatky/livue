# LAN と Tailscale で視聴する

LAN だけを使う場合は [README の LAN 構成](../README.md#自宅のスマートフォンやタブレットで視聴する)が簡単です。このページでは Tailscale だけを使う方法と、LAN と併用する方法を説明します。

## 準備

- サーバーで Docker Compose 2.24.4 以降と Python 3.9 以降を使えるようにします。Python の追加パッケージは不要です。
- サーバーと視聴端末を同じ Tailnet に接続します。サーバーの Tailscale IPv4 宛てに TCP 18080 と UDP 8189 の両方が届くことを確認します。
- 既存の Livue が動いている場合は、以前の起動方法に対応する停止コマンドを使います。同名の Compose プロジェクト `livue-tailnet` がないことを確認してください。

ログイン機能はありません。指定したアドレスに接続できる端末が視聴できます。Tailscale の経路では Tailscale が通信を暗号化します。LAN の画面や API は HTTP です。インターネットへのポート転送や Funnel は使わないでください。

## 設定を生成する

ソースのルートで実行します。受信サーバーの URL は自宅の環境に合わせて変更します。接続先を省略するとテスト映像を再生できます。

```sh
TV_IP=$(tailscale ip -4) &&
python3 scripts/tailnet.py --http-ip "$TV_IP" \
  --mirakurun-url http://192.168.1.10:40772 > compose.remote.json
```

LAN も使う場合は、代わりに次のコマンドを実行します。`--lan-ip` に Livue ホストのプライベート IPv4 を指定します。

```sh
TV_IP=$(tailscale ip -4) &&
python3 scripts/tailnet.py --http-ip "$TV_IP" --lan-ip 192.168.1.20 \
  --mirakurun-url http://192.168.1.10:40772 > compose.remote.json
```

このスクリプトは `.env` を読みません。TCP 18080、UDP 8189 を使用します。コーデックの初期値は `--codec h264`、`--codec h265`、`--codec av1` で指定できます。生成ファイルにはホストのパスや IP が含まれるため、共有しないでください。アドレスやソースの置き場所を変更するときは、既存の構成を停止してから再生成します。

## 起動と停止

```sh
docker compose --env-file /dev/null -f compose.remote.json up -d --build
docker compose --env-file /dev/null -f compose.remote.json ps
```

端末で `http://<サーバーのTailscale IPv4>:18080/` を開きます。LAN も指定した場合は、その IP でも視聴できます。画面は開けても映像が届かなければ、UDP 8189 の到達性とサーバーに割り当てた IP を確認します。

```sh
docker compose --env-file /dev/null -f compose.remote.json down
```

## Tailscale Serve を利用する場合

すでに HTTPS を使うための設定がある場合は、`--http-ip` の代わりに `--ip` と `--origin` を指定します。以下のホスト名は例です。

```sh
TV_IP=$(tailscale ip -4) &&
python3 scripts/tailnet.py --ip "$TV_IP" --origin https://tv.example.ts.net \
  --mirakurun-url http://192.168.1.10:40772 > compose.remote.json
```

この構成では画面と API はホストの `127.0.0.1:18080` にのみ公開されます。Serve からこのアドレスに転送し、ブラウザの Host を保持してください。映像は引き続き Tailscale IPv4 の UDP 8189 を使用します。スクリプトは Serve の設定を変更しません。
