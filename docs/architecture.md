# アーキテクチャと改造ガイド

Livue を fork して改善・カスタマイズしたい方向けに、システム全体の仕組み、コードの責務、主な改造ポイント、設計上の制約をまとめています。ローカルでのビルドやテスト手順は [開発と不具合報告](../CONTRIBUTING.md) を参照してください。

## システム全体像

Livue は、映像配信を担う **MediaMTX（`media` コンテナ）** と、API・選局制御・エンコード起動・画面配信を担う **Go 製サーバー（`app` コンテナ）** の 2 コンテナで構成されます。

`compose.yaml` では `app` に `network_mode: service:media` を指定しており、2 つのコンテナが同じネットワーク空間を共有します。これにより、Go・FFmpeg・MediaMTX 間の通信はすべてコンテナ内部の `127.0.0.1` に閉じ、外部へ公開するのは画面/API 用の TCP ポートと WebRTC 用の UDP ポートだけに限定しています。

```mermaid
flowchart LR
  Browser["ブラウザ (Vue 3 UI)"]
  subgraph SharedNet["Docker 共有ネットワーク (media / app)"]
    Go["Go サーバー (cmd/livue / TCP :8080, :8081)"]
    FFmpeg["FFmpeg 子プロセス (テスト映像 / MPEG-TS 変換)"]
    MTX["MediaMTX (RTSP :8554 / WHEP :8889 / API :9997)"]
    UDP["WebRTC UDP :8189"]
  end
  Tuner["Mirakurun / mirakc<br/>(MIRAKURUN_URL)"]

  Browser -- "HTTP API・静的ファイル" --> Go
  Browser -. "WebRTC 映像・音声 (UDP)" .-> UDP
  UDP --- MTX
  Go -- "局一覧・EPG・チューナー確認" --> Tuner
  Go -- "起動・終了制御" --> FFmpeg
  Tuner -- "MPEG-TS ストリーム" --> FFmpeg
  FFmpeg -- "RTSP over TCP (127.0.0.1:8554)" --> MTX
  Go -- "WHEP 中継 (127.0.0.1:8889)" --> MTX
  Go -- "準備確認・切断 (127.0.0.1:9997)" --> MTX
```

### ポートと内部通信の対応

| 役割 | コンテナ内アドレス | ホスト公開ポート（既定） | 備考 |
| --- | --- | --- | --- |
| 画面・API（標準） | `:8080` | `0.0.0.0:18080`（TCP） | `LIVUE_BIND_IP` で待ち受け先を制限可能 |
| 画面・API（LAN 専用） | `:8081` | `${LIVUE_LAN_IP}:18080`（TCP） | `LIVUE_LAN_IP` 指定時のみ起動 |
| WebRTC メディア | `:${LIVUE_WEBRTC_PORT}` | `8189`（UDP） | 画面と同じ IPv4 アドレスで公開。MediaMTX が直接送受信 |
| MediaMTX RTSP 入力 | `127.0.0.1:8554` | 非公開 | FFmpeg から TCP で送信（`mediamtx.yml`） |
| MediaMTX WHEP | `127.0.0.1:8889` | 非公開 | Go サーバーがプロキシ中継 |
| MediaMTX Control API | `127.0.0.1:9997` | 非公開 | 配信準備の確認と切断に使用 |

## 選局から再生・終了までの流れ

```mermaid
sequenceDiagram
  participant B as ブラウザ (ui/src)
  participant G as Go サーバー (cmd/livue)
  participant F as FFmpeg
  participant M as MediaMTX
  participant T as Mirakurun / mirakc

  B->>G: GET /api/channels
  G->>T: GET /api/services, EPG 取得 (全体 800ms 上限)
  G-->>B: 局一覧 + 推奨ビットレート表

  B->>G: POST /api/sessions (Idempotency-Key 付き)
  G->>T: GET /api/tuners (空き GR チューナー確認)
  G->>F: FFmpeg 起動 (ランダムな path へ RTSP 配信)
  F->>T: GET /api/services/{id}/stream (Priority: 0)
  F->>M: RTSP 配信 (127.0.0.1:8554/{path})
  G-->>B: 202 Accepted (state: starting)

  B->>G: GET /api/sessions/{id}?wait=ready
  loop 20ms 間隔・最大 10 秒
    G->>M: GET /v3/paths/list (映像+音声の 2 トラック待機)
  end
  G-->>B: 200 OK (state: ready, whepUrl)

  B->>G: POST /api/sessions/{id}/whep (SDP Offer)
  G->>M: POST /{path}/whep?owner={乱数}
  M-->>G: 201 Created (SDP Answer, Location)
  G-->>B: 201 Created (ICE 候補を絞り込んだ SDP Answer)
  M-->>B: WebRTC 映像・音声 (UDP :8189)

  loop 10 秒ごと
    B->>G: POST /api/sessions/{id}/heartbeat (期限を +30 秒延長)
  end

  B->>G: DELETE /api/sessions/{id}/whep/{peer} & DELETE /api/sessions/{id}
  G->>M: DELETE /{path}/whep/... (失敗時は API で kick)
  Note over G,F: 視聴者が 0 人になってから 10 秒間は再利用のため維持し、その後 FFmpeg を停止
```

### 配信のライフサイクル要点

- **低遅延エンコードと初回フレーム対策**: FFmpeg（`cmd/livue/source.go`）は映像を `yadif` でインターレース解除して変換し、WebRTC 接続直後にキーフレームを取りこぼさないよう起動直後の `0.13`〜`0.8` 秒にキーフレームを追加挿入しています（以降は GOP 15）。音声は Opus 48 kHz・ステレオ・96 kbps です。
- **同時視聴時の設定共有**: すでに別端末が同じ放送局を視聴している場合、`POST /api/sessions` は `409 Conflict` とともに現在配信中の画質情報ヘッダー（`Livue-Quality` / `Livue-Codec` / `Livue-Bitrate-Kbps`）を返します。フロントエンド（`ui/src/usePlayback.js`）はこれを検知して自動的に同じ設定へ合わせ、一時設定（保存なし）で同時視聴を開始します。
- **アイドル保持と異常終了時の解放**: 最後の視聴者が離脱してから 10 秒間（`idleUntil`）は FFmpeg を止めずに待機し、同じ局への再接続を高速化します。別の局や別画質へ切り替える場合は待機せず直ちに旧 FFmpeg を停止します。ブラウザが強制終了して `DELETE` が届かなかった場合は、セッションの有効期限（最後の生存通知から 30 秒）が切れた後に 10 秒待機して停止します。

## コード構成と責務

### バックエンド（`cmd/livue/`）

外部ライブラリに依存せず、Go 標準ライブラリだけで構成されています（`go.mod`）。

| ファイル | 主な責務 |
| --- | --- |
| `main.go` | HTTP ルーティング、視聴セッション管理、FFmpeg 起動と MediaMTX 準備待機、アイドル停止、グレースフルシャットダウン |
| `source.go` | Mirakurun / mirakc との通信（局一覧・EPG・チューナー空き確認）、テスト映像生成、FFmpeg コマンド組み立て、解像度・推奨ビットレート定義 |
| `whep.go` | MediaMTX の WHEP エンドポイント中継、接続先に応じた ICE 候補の選択と書き換え |
| `cleanup.go` | WebRTC ピアの確実な切断（WHEP `DELETE` リトライ、失敗時の MediaMTX Control API 照合と `kick`、バックオフ付き再試行） |
| `origin.go` | `Host` / `Origin` / `Sec-Fetch-Site` によるアクセス制限、起動時エンドポイント設定の検証、ホスト別のセッション名前空間分離（`scoped`） |

### フロントエンド（`ui/src/`）

Vue 3 + Tailwind CSS v4 + Reka UI / shadcn-vue を Vite で単一ビルドし、`ui/dist/` を Go サーバーから静的配信します。

| ファイル | 主な責務 |
| --- | --- |
| `App.vue` | 視聴画面レイアウト、操作バー（音声・停止・設定・横幅いっぱい・ブラウザ内全画面・PiP・全画面）、番組情報表示 |
| `usePlayback.js` | 局一覧の取得と 60 秒ごとの定期更新、選局・再接続（指数バックオフ最大 3 回）、同時視聴時の自動追従、H.265/AV1 失敗時の H.264 切り替え案内、Performance API 計測マーク |
| `useAudioBoost.js` | Web Audio API で受信した音声をブラウザ内で増幅し、ピークを抑えて再生する。音量の変更時に視聴セッションを作り直す必要はない |
| `player.js` | セッション所有権の直列化キュー（`ownership`）、`Idempotency-Key` を使ったセッション作成・未解決セッションの回収、WebRTC 接続（WebKit 向け ICE 収集対策 `gather`）、自動再生ブロック時の手動再生復帰（`playStream`） |
| `preferences.js` | 解像度・コーデック・ビットレート・音量ブーストの選択肢の定義、`localStorage` への保存・読み込み |
| `components/ChannelList.vue` | リモコン番号・局名・現在番組のチャンネル一覧 UI |
| `components/PlaybackSettings.vue` | 解像度・コーデック・ビットレート・音量ブーストの設定と通信量の目安の表示 |
| `components/Button.vue` | shadcn-vue ベースの汎用ボタンコンポーネント |

### 運用・配布スクリプト（`scripts/` とルート設定）

| ファイル | 主な責務 |
| --- | --- |
| `scripts/tailnet.py` | Tailscale / LAN 併用 / Tailscale Serve 用の Compose 設定 JSON を生成・検証（標準ライブラリのみ） |
| `scripts/release.py` | 配布用ソース ZIP（`dist/livue-0.1.0.zip`）を明示的なファイル一覧から生成 |
| `compose.yaml` / `compose.lan.yaml` / `compose.ipv6.yaml` | 標準・LAN・IPv6 ループバック用の Docker Compose 定義 |
| `mediamtx.yml` | MediaMTX の最小設定（RTSP TCP のみ有効、RTMP/HLS/SRT 無効、API は `127.0.0.1` 限定） |

## 目的別の改造ポイントガイド

fork して機能を追加・変更したい場合、まず確認すべき箇所をまとめました。

| やりたいこと | 主な変更対象 | 補足 |
| --- | --- | --- |
| **ハードウェアエンコード対応**（VAAPI / NVENC / QSV / VideoToolbox 等） | `cmd/livue/source.go`（`encoder()`）、`Dockerfile`、`compose.yaml` | `Dockerfile` は現在 Alpine の `ffmpeg` パッケージ＋非 root（`USER 65534:65534`）で動作します。GPU デバイス（`/dev/dri` 等）を使う場合はデバイス公開と権限調整も必要です |
| **解像度・ビットレート・コーデックの追加や調整** | `cmd/livue/source.go`（`profiles`, `recommendedKbps`, `encoder()`）、`cmd/livue/main.go`（`create()` の許可値と `validCodec()`）、`ui/src/preferences.js` | ビットレートの許可一覧は Go 側と JS 側の両方で定義しているため、双方を揃えて変更します |
| **BS・CS やサブチャンネルの表示対応** | `cmd/livue/source.go`（`channels()`, `available()`） | 現在は `Type == 1`、`Band.Type == "GR"` に絞り、物理チャンネル（`Band.Channel`）ごとに先頭 1 サービスだけを採用しています。チューナー空き確認も `"GR"` 固定です |
| **配信のアイドル保持時間・セッション期限の変更** | `cmd/livue/main.go`（`create()`, `inspect()`, `detach()`）、`ui/src/player.js`（`heartbeat` 間隔） | 既定は生存通知 10 秒間隔、セッション期限 30 秒、アイドル保持 10 秒です |
| **UI レイアウト・操作バー・番組表表示の改善** | `ui/src/App.vue`、`ui/src/components/*.vue`、`ui/input.css` | 変更後は `npm --prefix ui run build` で `ui/dist/` を更新します |
| **選局時間の計測や自動再接続の調整** | `ui/src/usePlayback.js`、`ui/src/player.js` | `usePlayback.js` は `livue-select-to-frame` などの Performance Measure を記録しており、ブラウザの開発者ツールから選局時間を測定できます |
| **生成する Compose 設定のポート変更** | `scripts/tailnet.py`、`scripts/test_tailnet.py` | 現在は `18080` / `8189` がスクリプト内に固定されています |

## HTTP API の概要

Go サーバーが公開する API は次のとおりです。すべてのレスポンスに `Cache-Control: no-store` と `X-Frame-Options: DENY` が付与され、`POST` ボディは最大 64 KiB（65,536 バイト）に制限されています。

| メソッド・パス | 役割 | 主なヘッダー・ステータス |
| --- | --- | --- |
| `GET /api/channels` | 放送局一覧と現在/次の番組を取得 | 応答ヘッダーに `Livue-Recommended-Kbps`、`Livue-Codec`。受信サーバー障害時は `502` |
| `POST /api/sessions` | 視聴セッションを作成（必要なら FFmpeg を起動） | `Content-Type: application/json`、任意で `Idempotency-Key`（UUID）。`201`（準備済み）/ `202`（起動中）/ `409`（別ストリーム視聴中）/ `503`（空きチューナーなし） |
| `GET /api/sessions/{id}` | セッション状態を取得（`?wait=ready` で最大 10 秒待機） | `200`（`ready` 時は `whepUrl` を含む）/ `404` |
| `POST /api/sessions/{id}/heartbeat` | セッションの有効期限を 30 秒延長 | `204` / `404` |
| `DELETE /api/sessions/{id}` | 視聴セッションを終了し、WebRTC ピアを切断 | `204` / `503`（切断未確認） |
| `POST /api/sessions/{id}/whep` | SDP Offer を MediaMTX へ中継して Answer を返す | `Content-Type: application/sdp`。`201`（`Location` にピア切断 URL） |
| `DELETE /api/sessions/{id}/whep/{peer}` | 個別の WebRTC ピアを切断 | `204` / `503` |
| `GET /` | `ui/dist/` の静的ファイル配信 | `/licenses.md` もここから配信 |

## 改修時に守るべき設計上の制約

Livue には、ログイン機能を持たないまま安全かつ安定して動かすための不変条件があります。改修時は次の点を壊さないよう注意してください。

- **オリジンとホストの厳格な検証（`origin.go`）**: 認証がないため、別サイトからの CSRF や DNS Rebinding を防ぐ目的で `Sec-Fetch-Site: cross-site` を拒否し、`Host` と `Origin` を許可されたアドレスに厳密一致させています。プロキシ配下に置く場合も、転送ヘッダー（`X-Forwarded-*`）を無条件に信頼しない設計です。
- **LAN と Tailscale 間のセッション分離（`scoped()`）**: LAN と Tailscale を併用するとき、公開セッション ID に内部プレフィックスを含めず、サーバー側で `r.Host` 単位に名前空間を分けています。標準構成では `directIP()` が `Host` のアドレスと公開ポートを検証し、`directCandidates()` が MediaMTX の `127.0.0.1` の UDP 候補をその接続先に書き換えます。`localhost` にはループバック候補を返します。従来の固定アドレス構成では `filterCandidates()` が各経路の候補だけを返します。
- **選局と所有権の直列化**: サーバー側は `server.change` ロックで旧 FFmpeg の完全終了を待ってから新エンコーダを起動し（チューナー競合を防止）、フロントエンド側は `player.js` の `ownership` キューで遅延応答によるセッションリークを防いでいます。
- **WebRTC 切断の確実な後始末（`cleanup.go`）**: WHEP の `DELETE` が一時的に失敗した場合でも、MediaMTX のセッション一覧から付与した `owner` クエリと配信世代（`generation`）で対象ピアを特定して `kick` し、失敗時はバックオフ付きで再試行します。
- **配布ファイル一覧の同期（`scripts/release.py`）**: ソース配布 ZIP は `scripts/release.py` 内の `FILES` に列挙されたファイルのみ収録します。新しいソースファイルやドキュメントを追加した場合は、`FILES` の更新もあわせて行ってください。
