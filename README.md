# hostmesh-mcp

1 台の MCP サーバーに接続して、ローカルとメッシュ内の別ホストの OS、稼働時間、CPU、メモリ、プロセス、ディスクを監視できる。ピアは接続先の情報を交換し、到達できる相手と自動で直結する。共通の中継を許可すると、直結できない相手も照会できる。

例えば、外向きにしか接続できない機器が遅くなったとき、手元のエージェントに「各ホストのメモリの空きと CPU 使用率を比較し、負荷が高いホストの上位プロセスを教えて」と依頼できる。設定を有効にしたホストでは、[直近 5 分の CPU とメモリ](#cpu-とメモリの短期履歴)も確認できる。長期保存やアラート通知は行わない。

## はじめに

Linux（x86-64・ARM64）で次の 1 行を実行すると、最新の配布版を `~/.local/bin/hostmesh-mcp` にインストールする。Windows x64 はリリースの ZIP、macOS はソースから導入できる。[GitHub Releases](https://github.com/TakashiSasaki/hostmesh-mcp/releases/latest)・[OS 別の導入と検証](INSTALL.md)

```sh
curl -fsSL https://github.com/TakashiSasaki/hostmesh-mcp/releases/latest/download/install.sh | sh
```

まずは MCP クライアントにインストール先の絶対パスを登録し、引数に `stdio` を指定する。次は設定例。接続後に `host_status` を `{"sections":["system","memory"]}` で呼ぶと、このホストの OS とメモリが返る。

```json
{
  "mcpServers": {
    "hostmesh": {
      "command": "/home/your-user/.local/bin/hostmesh-mcp",
      "args": ["stdio"]
    }
  }
}
```

監視用の `stdio` と HTTP は既定で読み取り専用。Linux でローカルプロセスの終了も許可する場合だけ、[明示的に有効にする](#ローカルプロセスの終了)。証明書の発行やピア設定の編集には[管理用 STDIO MCP](ADMIN.md) を使う。

複数ホストの監視には [`serve` でピアを起動](OPERATIONS.md#ピアを起動して監視する)し、接続先を監視用 HTTP の `/mcp` に切り替える。既定の台帳は `stdio` と `serve` が共用するので、切り替え前にクライアントから `stdio` を停止する。並行起動時は `state_dir` を分ける。

## 対応環境

Linux 版は x86-64 と ARM64 に対応し、自動更新と `supervise` を利用できる。ピア間の mTLS と証明書の自動更新は Linux・macOS・Windows で利用できる。

macOS 版は Apple Silicon と Intel に対応する。`stdio` と `serve` の両方でプロセス情報を読み取れる。`process_kill` は登録せず、`server_config.allow_process_kill` は常に `false` を返す。ディスク一覧には APFS コンテナとボリュームを含む。コンテナ内の空き容量は共有される。

Windows 版は Windows ホスト上で動く読み取り専用の `hostmesh-mcp.exe`。プロセスの CPU 使用率とワーキングセット、物理メモリ、実際のページファイル別使用量（`swap.page_files`）、システムドライブなどを取得する。

## 使い方

| やりたいこと | 最初に開く手順 |
| --- | --- |
| Linux・macOS・Windows に導入する、旧版の台帳を移す | [インストールと移行](INSTALL.md) |
| MCP クライアントでこのホストを監視する | [ローカル監視用の STDIO 接続](#ビルドと単体起動)・[監視ツールと入力例](#状態照会)・[起動済みピアに curl で照会](OPERATIONS.md#curl-で監視用-mcp-を照会する) |
| 1 台の MCP エンドポイント経由で別ホストも監視する | [2 台の設定と初めてのリモート照会](#2-台を接続する)・[ピア間の mTLS](#ピア間の-mtls) |
| LAN と VPN の両方から同じピアに接続する | [複数 NIC の設定例と注意点](#lan-と-vpn-を併用する) |
| 全台を比較し、負荷の高いホストや応答しないピアを探す | [メッシュの一括照会](#メッシュの一括照会) |
| 数分前からの CPU 使用率と空きメモリを調べる | [短期履歴の設定と取得](#cpu-とメモリの短期履歴) |
| サービスが停止してプロセス一覧から消えたときに調べる | [サービスの状態](#サービスの状態) |
| **管理者が手動で運用する** | [CLI 管理ガイド](OPERATIONS.md)（設定、起動・停止、証明書、常駐・更新） |
| **エージェントに管理を任せる** | [エージェント管理ガイド](ADMIN.md)（管理 MCP の接続設定、シェル経由の操作、依頼例） |
| CA を立てて参加申請を承認・失効する | [CA ホストと参加ピアで行う手順](CA.md) |
| 接続・台帳・認証・更新・障害時の動作を理解する | [システム設計](DESIGN.md)・[CA の配置と信頼関係](DESIGN.md#ca-の配置と信頼関係) |
| Linux ピアを自動更新する | [systemd または supervise による常駐・更新](UPDATING.md) |

Linux ARM64 での常駐メモリの目安は、v0.0.35 の実測で mTLS ピア 1 プロセスが約 22 MiB、CA とピアを同じホストで別々に起動すると合計約 30 MiB。Linux の自動更新用に `supervise` でピアを起動すると親子合計で約 46 MiB。いずれも共有ページを按分した値（PSS）。[構成別の実測値と測定条件](TESTING.md#linux-arm64-の常駐メモリ)

## エージェントから管理する

管理用 STDIO MCP は `hostmesh-mcp mcp` で起動し、最初に `admin_help` を呼ぶ。CLI では `hostmesh-mcp help administration` と `hostmesh-mcp admin list` から同じ業務を探せる。ピアと CA の初回準備、証明書、設定編集、サービスの運転、Linux の更新に対応する。[管理クライアントの設定・操作例](ADMIN.md)

## CLI で使い方を調べる

`hostmesh-mcp --help` でコマンド一覧、`hostmesh-mcp help monitoring` で監視用 MCP の呼び出し例、`hostmesh-mcp help ca` で CA の操作一覧を表示する。初回登録を担当するエージェントは **`hostmesh-mcp help enrollment`** から始めると、バイナリ単体で CSR の確認、登録プロファイルの例、承認・見送り、証明書の返却までの手順を確認できる。[CA の運用手順](CA.md#ノードを登録する)

## ビルドと単体起動

```sh
go build -o hostmesh-mcp ./cmd/hostmesh-mcp
./hostmesh-mcp version
./hostmesh-mcp stdio
```

MCP クライアントのコマンド設定では、実行ファイルへの絶対パスと引数 `stdio` を指定する。`state.json` と `state.lock` の既定の保存先は、OS のユーザー設定ディレクトリ配下の `hostmesh-mcp/state`。同じマシンで複数ノードを動かすときは、ノードごとに `stdio -state-dir` またはピア設定の `state_dir` を指定する。[OS 別のパスと既存台帳の移行方法](INSTALL.md#既存環境からの更新)

クライアントが接続したら、`server_version` に `{}` を渡すとサーバー名と版を確認できる。次に `host_status` に `{"sections":["memory"]}` を渡すと、このホストのメモリを取得できる。

## ピア設定のひな型を出力する

`config example` は編集用の JSON を標準出力に表示する。

```sh
./hostmesh-mcp config example                     # 待ち受けるピア
./hostmesh-mcp config example -join               # 既存のピアに発信するノード
./hostmesh-mcp config example -mtls               # mTLS で待ち受けるピア
./hostmesh-mcp config example -join -mtls > b.json
./hostmesh-mcp config example -history           # CPU・メモリの短期履歴を有効にする
./hostmesh-mcp config example -service caddy.service   # Linux でサービスの状態も返す
```

例のアドレスは `127.0.0.1:7443`。別ホスト間で使うときは、待ち受け側の `listen` に自分の閉域アドレス、`advertise` と参加側の `seeds` に参加側から到達できる待ち受け先を指定する。`-mtls` は CA 証明書・ノード証明書・秘密鍵のパスを追加する。各ノードのファイルに合わせて編集し、`./hostmesh-mcp serve -config b.json` で起動する。各項目の意味は `./hostmesh-mcp config example -help` でも確認できる。

同じホスト上で両方のひな型を使う場合は、次の例のようにノードごとに異なる `state_dir` を指定し、参加側で `"mcp_listen": ""` または別のループバックポートを設定する。

## 設定ファイルを検査する

```sh
./hostmesh-mcp config check -config peer.json
```

`serve` と共通の規則で JSON、設定項目、待受先の形式、ピア設定の整合性を検査する。mTLS の場合は、指定ファイルを読み、CA によるノード証明書の検証と秘密鍵との照合も行う。成功時は標準出力に `Configuration OK` とピアの通信方式、実効シードの件数と取得元を表示して終了コード 0 を返す。設定エラー時は標準エラー出力に理由を表示して 1 を返す。

稼働中のノードと同じ設定にも使える。状態ディレクトリの作成・ロック・更新、待ち受け、ピアへの接続は行わない。ポートの空き状況、永続化済みノード ID との一致、ピアへの到達性は実際の起動・接続時に確認される。

## 2 台を接続する

A の設定 `a.json` の例。

```json
{
  "mcp_listen": "127.0.0.1:8787",
  "state_dir": "/tmp/hostmesh-mcp-demo-a",
  "filesystems": ["/"],
  "peer": {
    "listen": "127.0.0.1:7443",
    "advertise": ["127.0.0.1:7443"]
  }
}
```

B の設定 `b.json` の例。

```json
{
  "mcp_listen": "",
  "state_dir": "/tmp/hostmesh-mcp-demo-b",
  "peer": {
    "seeds": ["127.0.0.1:7443"]
  }
}
```

別々の端末で `./hostmesh-mcp serve -config a.json` と `./hostmesh-mcp serve -config b.json` を実行する。配布版を使う場合は `./hostmesh-mcp` をインストール先の絶対パスに置き換える。

上の設定は同じ Linux ホストで試すためのもの。別ホストで使う場合は `peer.listen`、`peer.advertise`、`peer.seeds` に閉域で到達できるアドレスを使う。**平文モードにはピアの認証・暗号化がない。** ポートに到達できる相手が参加してホスト情報を照会できるので、接続元を信頼できる端末に限定するか、[mTLS](#ピア間の-mtls) を使う。

監視クライアント用の `mcp_listen` はループバック専用。別の PC のクライアントから使う場合は、その PC もピアとして参加させるか、SSH ポート転送を使う。クライアントには Streamable HTTP と次の URL を指定する。

MCP クライアントから A の `http://127.0.0.1:8787/mcp` に接続する。`host_list` で B の ID を確認し、`host_status` に `{"target":{"node_id":"B の ID"},"sections":["memory"]}` を渡す。接続は B が始めるが、A がその双方向リンクで B に採取を依頼できる。`target` を省略するとローカルを採取する。 `host_list` の `is_local: true` は、MCP クライアントが接続しているノードを示す。同じホスト名を持つピアは `node_id` で指定できる。

A と B が C を共通中継にする場合は、C で `peer.relay: true` と `peer.listen` を設定する。A と B のシードに C のアドレスを設定し、両方の `peer.trusted_relays` に C の起動ログに出る `node_id` を追加する。`peer.deny_nodes` に設定した ID の接続と照会を拒否する。設定変更はプロセスの起動時に適用する。

## LAN と VPN を併用する

**通常はホストごとに 1 プロセスでよい。** 有線 LAN、Wi-Fi、Tailscale など、OS が認識する複数のインターフェースを同じ `node_id` で扱う。

- VPN 内からだけ接続を受ける場合は、`peer.listen` を VPN の IP とポートにする。`peer.advertise` にも同じ宛先を 1 件指定する。
- 外向きにしか接続しない機器は `peer.listen` と `peer.advertise` を省き、`peer.seeds` または自分の証明書のシードを使う。どちらの側からも、確立した接続を使って照会できる。
- LAN と VPN の両方から受ける場合は、次の例のように待受を 1 つにし、ほかのピアが使える接続先を複数載せる。例の IP とファイルパスは実際の環境に置き換える。

```json
{
  "mcp_listen": "127.0.0.1:8787",
  "peer": {
    "listen": "0.0.0.0:7443",
    "advertise": ["192.0.2.60:7443", "100.100.0.60:7443"],
    "ca_file": "/etc/hostmesh-mcp/ca.pem",
    "cert_file": "/etc/hostmesh-mcp/node.pem",
    "key_file": "/etc/hostmesh-mcp/node.key"
  }
}
```

この例は mTLS を使う。CA の[登録プロファイル](CA.md#ノードを登録する)の `ip_addresses` に両方の IP を含める。DNS 名で接続する場合は対応する `dns_names` を用意する。**ワイルドカード待受では、広告に含めなかった NIC からも接続を受ける可能性がある。** IPv4・IPv6 ともに実際の待受を確認し、ファイアウォールで許可する送信元と NIC を限定する。監視用 HTTP はループバック専用。

`host_list` ではこのピアが 1 件になり、`peer_endpoints` に 2 件の接続候補が載る。参加する側は到達できる方をシードに指定すればよい。台帳から知った接続先を順に試し、実際の送信経路は OS が決める。LAN 優先などの設定はない。接続が切れると自動で再接続を試みる。回線障害の検出に無通信期限の 90 秒を要する場合があり、その間は照会が失敗し得る。[仮想回線の切り替え試験](TESTING.md#接続中に片方の回線を切る試験)`target.ip` は同名ホストを区別する値で、利用する経路は指定しない。

監視用の `host_status` で `{"target":{"hostname":"nas"},"sections":["network"]}` を指定すると、対象から見える NIC ごとの IP と状態が分かる。台帳用 IP は最大 64 件。`peer.share_addresses: false` の場合は台帳とピアへの応答でアドレスを隠すが、広告した接続先は相手に見える。[複数 NIC の扱いと制約](DESIGN.md#複数の-nic-と-vpn)

## 同じ接続先でピアを更新する

Linux 版 0.0.30 以降は、更新設定の `"source": "github"` で公式 GitHub Releases の Latest を追跡する。各ピアは GitHub のリリース証明とバイナリの SHA-256 を検証する。Linux で `hostmesh-mcp update check -config updater.json` により署名付き公開版を確認し、`update apply` で適用できる。systemd を使わない機器では、監督用コピーを `hostmesh-mcp-supervisor supervise -config updater.json` で起動すると、ピアの再起動と署名付き更新を自動化できる。systemd での定期適用には同梱のユーザータイマーを使える。[更新設定・署名・復旧手順](UPDATING.md)

常駐ピアには固定の MCP ポートとピアポートを設定する。更新時には短い切断を許容し、MCP クライアントは登録済みの URL に再接続する。

1. 旧版の稼働中に新版バイナリを別ファイルに配置し、新版の `config check -config peer.json` で運用中の設定を検査する。
2. 旧版を正常終了させ、終了を待ってから、新版を同じ設定で `serve -config peer.json` として起動する。同じ `state_dir` と、mTLS では同じノード証明書・鍵を使い、`node_id` を引き継ぐ。
3. 従来の MCP URL に再接続し、`server_version` と `server_config` で新版のバージョンと従来のノード ID を確認する。メッシュ参加時は、別のピアから従来の ID で `host_status` を呼び、`sections.system.server_version` を照合できる。

## 同じホストで独立したピアを並行起動する

新旧の挙動を比較する場合などは、別々のノード ID と待受先を使って同時に稼働できる。以下は 2 組の設定例。ピア用の IP は、そのホストが閉域網で使用するアドレスに置き換える。

| 設定 | 旧プロセスの例 | 新プロセスの例 |
| --- | --- | --- |
| `state_dir` | `/var/lib/hostmesh-mcp/blue` | `/var/lib/hostmesh-mcp/green` |
| `mcp_listen` | `127.0.0.1:8787` | `127.0.0.1:8788` |
| `peer.listen` と `peer.advertise` の接続先 | `10.0.0.5:7443` | `10.0.0.5:7444` |

各組に固有の `node_id` を使う。平文では空の状態ディレクトリで初回起動すると ID が発行される。mTLS では共通の CA からそれぞれ別の UUID の証明書を発行し、組ごとに証明書と秘密鍵を設定する。次回以降は各組の状態ディレクトリと ID を再利用できる。

1. 新版を別の実行ファイルに配置する。新版の `config check -config green.json` を通し、旧版の稼働中に新版を `serve -config green.json` で起動する。新版のシードには更新中も稼働する別のピアを指定できる。
2. 新版の MCP 入口で `server_config` を呼び、`node_id` と待受先を確認する。別の稼働中ピアから `host_status` を `{"target":{"node_id":"新版の UUID"},"sections":["system"]}` で呼び、応答中の `node_id` と `sections.system.server_version` が新版に一致することを確認する。同一ホストで併存中はホスト名と IP が一致するので、照会先に UUID を使う。
3. 旧版の MCP 入口を使っているクライアントは新版の入口へ再接続する。旧版を固定シードまたは中継にしているピアでは、必要な接続先や `trusted_relays` を新版に切り替えて経路を確認する。
4. 確認が通ったら旧版のサービスだけを停止する。手動起動なら旧プロセスの PID に `SIGTERM` を送り、終了を待つ。別の稼働中ピアから新版の UUID を再度照会する。新版の起動や照会に失敗した場合は旧版を稼働させたまま、設定とログを確認する。

## ピア間の mTLS

**初回登録から 2 台をつなぐ場合**は、先に 1 つの CA を用意し、A と B に別々のノード ID と証明書を発行する。各ピアで秘密鍵と CSR を生成し、CA ホストで CSR を検査・承認する。手動 CLI と管理 MCP は同じ CA を使える。[CA の新設](CA.md#新しい-ca-を一括生成する)・[CLI の初回登録](CA.md#ノードを登録する)・[管理 MCP の初回登録](ADMIN.md#登録と設定の受け渡し)

1. 待受側 A の証明書には、B が A に接続する際の DNS 名または IP アドレスを登録する。A を起動してピア用の待受ポートとノード ID を控える。別ホスト間では B から到達できるアドレスを使う。
2. B の発行プロファイルの `seeds` に A のピア用 `host:port` を入れる。B のピア設定では `peer.seeds` を省略して起動する。B の監視用 MCP で `server_config({})` を呼び、`peer.security` が `mtls`、`peer.seed_source` が `certificate`、`peer.seeds` が A のピア用アドレスであることを確認する。[設定でシードを指定する場合の優先順](#参加ノードの証明書にシードを含める)
3. A と B それぞれの監視用 MCP で `host_list({})` を呼び、相手の ID が `is_local: false`、`connection_state: "connected"` になるのを確認する。次の引数で `host_status` を呼ぶ。A からは B の ID、B からは A の ID を指定する。

   ```json
   {"target":{"node_id":"相手のノード ID"},"sections":["system","memory"]}
   ```

   応答の `node.node_id` が相手の ID、`route.kind` が `direct` なら、直結した相手から取得できている。同じマシン上の 2 プロセスでもこの方法で照会先を確かめられる。監視用 HTTP の URL とピア用の待受ポートは起動時に別々に表示される。[curl による監視照会の例](OPERATIONS.md#curl-で監視用-mcp-を照会する)

ピアの通信方式は `serve` の起動時に決まる。`peer.ca_file`、`peer.cert_file`、`peer.key_file` をすべて省略すると平文、3 点をすべて指定すると mTLS で起動する。一部だけ指定した場合や、証明書・鍵の読み込みや検証に失敗した場合は起動エラーになる。既存の `peer.security` 設定は省略できる。指定する場合は証明書の構成と一致する値（`plaintext` または `mtls`）を使う。

待ち受けと発信には同じ方式を使う。異なる方式のシードを指定してもハンドシェイクで終了し、その相手とは台帳の交換も状態照会の中継も行わない。mTLS では TLS 1.3 で相互認証し、ノード ID と台帳レコードの署名を検証する。MCP クライアントは stdio またはループバック HTTP で接続する。

次は A のピア設定例。B には B 固有の証明書と鍵を配置し、`seeds` に `["a.example.internal:7443"]` を指定する。既存ノードは `state_dir` を引き継ぎ、`host_list` の `is_local: true` に表示された UUID を証明書に使う。新規ノードは UUID v4 を一つ発行し、その値を証明書と初回の永続 ID に使う。

```json
{
  "peer": {
    "listen": ":7443",
    "advertise": ["a.example.internal:7443"],
    "ca_file": "/etc/hostmesh-mcp/ca.pem",
    "cert_file": "/etc/hostmesh-mcp/node.pem",
    "key_file": "/etc/hostmesh-mcp/node.key"
  }
}
```

**証明書の発行例**。各ノードで新しい作業ディレクトリに秘密鍵と CSR を作成し、CSR を CA 管理者に渡す。

```sh
umask 077
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out node.key
openssl req -new -key node.key -subj '/CN=a.example.internal' -out node.csr
```

CA 管理者はノードの UUID と接続用の DNS 名・IP を確認し、以下の `node.ext` の例をそのノードの値に置き換える。発信にも待ち受けにも使う証明書には両方の拡張鍵用途を設定する。

```ini
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=clientAuth,serverAuth
subjectAltName=URI:urn:hostmesh-mcp:node:7043f65e-b1f6-489d-a0d2-5d402035735d,DNS:a.example.internal,IP:192.0.2.10
```

CA 管理者は、参加ノード用の `node.ext` に初期接続先を設定する次の 1 行を追加できる。値は非クリティカル X.509 拡張の DER UTF8String で、カンマ区切りの `host:port` を 1〜16 件指定する。IPv6 の例は `[fd00::1]:7443`。

```ini
1.3.6.1.4.1.54392.3.36202.53280.64414.21169.48647.23055.51379.6491=ASN1:UTF8String:seed-a.example.internal:7443,seed-b.example.internal:7443
```

管理者の署名環境で既存の自己署名 CA を使って発行する。

```sh
openssl x509 -req -in node.csr -CA ca.pem -CAkey ca.key -CAcreateserial \
  -days 90 -sha256 -extfile node.ext -out node.pem
```

ノードに CA の公開証明書と発行済みのノード証明書を渡す。中間 CA がある場合、`cert_file` の PEM はノード証明書を先頭に中間証明書を続ける。CA の秘密鍵は署名環境で保管する。

設定と証明書は `serve` の起動時に読み込む。手動更新時は同じ UUID の証明書を配置し、期限前にノードを再起動する。有効期限に達したリンクは切断される。特定ノードの参加を取り消す場合は各ノードの `peer.deny_nodes` に ID を追加して再起動する。同じ `state_dir` で平文と mTLS を切り替えると、自ノードの ID は引き継ぎ、それまでの他ノードの台帳を破棄する。新しい方式のシードからピアを再発見する。

### 既存のピア接続による証明書の自動更新

mTLS ピアに初回の証明書を登録した後、次の設定を各ノードの `peer` オブジェクトに追加する。A → B → G → CA の例では、管理者が指定したホスト G で通常ピアと `ca serve` を起動する。B と G が更新経路を広告し、A が既存のピア接続から経路を発見する。リーダー選出は行わない。[経路の選択と障害時の動作](DESIGN.md#証明書の更新経路)A から CA への名前解決や TCP 接続は不要。機器上では Go バイナリ自身が処理する。

| ノード | `peer.renewal` の設定例 |
| --- | --- |
| A（更新元） | `{"url":"https://ca.example.internal:9443/.well-known/est/simplereenroll"}` |
| B（中継） | `{"relay":true}` |
| G（同じホストの CA に接続する出口） | `{"gateway":"127.0.0.1:9443"}` |

`url` のホスト名には CA の更新サーバー証明書に含まれる名前を使う。`gateway` は G から接続する実際の TCP 宛先。B や G 自身の証明書も更新する場合は同じオブジェクトに `url` を追加する。状態照会の `peer.relay` と証明書更新の中継は個別に設定する。経路上の各ピアには 0.0.19 以降が必要。更新設定を省略したピアは従来どおり動く。

新規の発行局は `hostmesh-mcp ca bootstrap -dir mesh-ca -server-name ca.example.internal` でルート CA・中間 CA・更新サーバー証明書・初期台帳を一括生成し、`hostmesh-mcp ca serve -config mesh-ca/online/ca.json` で起動できる。参加するピアでは `hostmesh-mcp peer csr -dir mesh-peer` で初回登録用の秘密鍵と CSR を生成し、`mesh-peer/node.csr` を管理者に渡す。発行用ホストでは別プロセスの通常ピアがメッシュからの更新要求を中継する。ひな型は `hostmesh-mcp ca config example` で取得できる。[中間 CA の準備・初回登録・失効手順](CA.md)

CA 側には、既存のクライアント証明書を mTLS で認証し、失効済みの資格での再発行を拒否する EST の `simplereenroll` 窓口を用意する。CA は CSR の署名、鍵の一致、ノードの参加許可を確認し、そのノードの URI SAN、必要な名前・用途、証明書内のシードを含む新しい証明書を返す。EST サーバー自体には URL のホスト名に有効な専用のサーバー証明書を発行し、更新元の `ca_file` から検証できるようにする。CA 署名鍵は発行側にだけ置く。[EST の再登録](https://www.rfc-editor.org/rfc/rfc7030#section-4.2)・[EST の転送形式](https://www.rfc-editor.org/rfc/rfc8951#section-3)

更新元は実効有効期間の約 3 分の 2 が過ぎると、現在の鍵で署名した CSR を送る。ネットワーク障害や CA の一時的な拒否時は再試行し、CA の `Retry-After` を尊重する。`cert_file` は公開証明書チェーン専用とし、秘密鍵と信頼する CA は別ファイルに置く。サービスアカウントに証明書配置ディレクトリの書き込みを許可する。新しい証明書の検証後、証明書ファイルをアトミックに置換して同じプロセス内で MCP とピア接続を起動し直す。`server_config` の証明書指紋と `not_after` で切り替えを確認できる。

鍵漏洩時は、その鍵で発行済みの証明書を CA で失効させ、同じ公開鍵での再発行を停止する。鍵交換と再登録は管理者が行う。この実装で CA の失効判断が効くのは再発行時。発行済みの証明書によるピア通信は、その有効期限または各ピアの `deny_nodes` の適用まで可能。期限切れでメッシュに接続できなくなった機器も手動で再登録する。

### 参加ノードの証明書にシードを含める

参加ノードでは `ca_file`、`cert_file`、`key_file` を設定し、`peer.seeds` を省略する。`config example -join -mtls` のひな型を使う場合は `seeds` 項目を削除する。初期接続先は次の優先順で決まる。

| 条件 | 実効シード | `peer.seed_source` |
| --- | --- | --- |
| 設定に `peer.seeds` がある | 指定した一覧。`[]` は初期シードへの発信を無効にする | `config` |
| 設定に一覧がなく、自ノードの検証済み証明書に拡張がある | 証明書内の一覧 | `certificate` |
| どちらもない | 空の一覧 | `none` |

接続先の名前とノード ID は従来どおり mTLS で検証する。シードの省略や空配列にかかわらず、既知のピアの再接続と台帳による発見は通常どおり動作する。

## メッシュの一括照会

監視用 MCP の `mesh_overview` に `{}` を渡すと、接続先を含む既知のホストを最大 100 台まで一度に比較できる。監視用 `stdio` で対象になるのはローカルだけ。メッシュを調べるときは `serve` の HTTP に接続する。照会の入口を 0.0.39 以降に更新すれば、0.0.38 のピアも対象になる。

| 知りたいこと | `mesh_overview` に渡す引数 |
| --- | --- |
| CPU 使用率の高い 5 台と、照会に問題があるホスト | `{"top":{"by":"cpu","count":5}}` |
| メモリの空き率が低い 3 台を素早く調べる | `{"sections":["memory"],"top":{"by":"memory","count":3}}` |
| ディスクの空き率が最も低いホストとパス | `{"sections":["filesystems"],"top":{"by":"filesystems","count":1}}` |
| 名前で選んだ 2 台の版と稼働時間 | `{"targets":[{"hostname":"build"},{"hostname":"nas"}],"sections":["system"]}` |
| 接続できているホストの版だけを調べる | `{"connected_only":true,"sections":["system"]}` |

まず `summary` で内訳を確認する。`ok` は指定項目の採取成功、`partial` は一部失敗、`unreachable` は到達不能、`failed` はタイムアウトなどの失敗を表す。採取成功だけでホストが正常とは判断できない。`hosts` の `observed_at` は各ホストの採取時刻で、全台同時とは限らない。失敗時は `error_code` や `failed_sections` を確認し、必要なら対象の `node_id` を使って `host_status` で詳細を調べる。

`sections` の既定値は `system`、`cpu`、`memory`、`filesystems`。各ホストの `least_free_filesystem` は設定されたパスのうち空き率が最も低いもの。`top` は全対象を採取した後で表示を絞る。順位 `rank` の付いた行に加えて、順位外の一部失敗・到達不能・失敗も残し、省いた成功行の数を `summary.omitted` に示す。CPU 計測を省くには `sections` から `cpu` を外す。採取台数も減らすには `targets` を指定する。同名のピアは `hostname` と `ip` の組か `node_id` で指定できる。

停止済みのノードが台帳に残り、既知のホストが 100 台を超える場合は、`connected_only: true` を指定できる。開始時に経路がないホストを除外してから 100 台の上限を適用する。`summary.skipped` は除外した台数で、`summary.total` に含めない。採取中に切断したホストの失敗は表示する。

経路だけを知りたい場合は `host_list` を使う。接続中は `route.kind` が `local`、`direct`、`relay` のいずれかになり、中継時には `route.relay_node_id` が付く。mTLS では `record_valid_until` に、検証済みの台帳レコードに紐づく証明書チェーンの最も早い有効期限を示す。最新の更新結果や失効状態は別途確認する。

### メモリの空きが少ないホストで上位プロセスを調べる

1. `mesh_overview` に `{"sections":["memory"],"top":{"by":"memory","count":1}}` を渡す。`hosts` から `rank: 1` の行を探す。順位付きの行がなければ、測定できたホストがないので失敗理由を確認する。
2. その行の `node_id` を次の例に入れ、`host_status` を呼ぶ。`sections.processes.items` に常駐メモリの大きい順で最大 5 件が返る。

```json
{
  "target": {"node_id": "順位が1のホストのID"},
  "sections": ["processes"],
  "process_sort": "memory",
  "process_limit": 5
}
```

CPU 負荷を調べるときは、最初の `sections` と `top.by`、次の `process_sort` の `memory` を `cpu` に変更する。

## 状態照会

`server_version` は、MCP クライアントが接続しているサーバーの名前とバージョンを返す。指定したピアのバージョンは `host_status` の `system.server_version` に含まれる。

読み取り専用の `server_config` に `{}` を渡すと、接続中のノードの `node_id`、MCP の方式、実際に割り当てられた待受先、ピア設定、シードの取得元、中継設定などが返る。`peer.security` は常駐モードで `plaintext` または `mtls`、stdio で `disabled`。mTLS の場合は `certificate` に発行者、有効期間、読み込み済みリーフ証明書の DER の SHA-256 指紋（16 進数）が入る。

```json
{"include_certificate": true}
```

この引数を `server_config` に渡すと `certificate.pem` に同じ公開リーフ証明書が入る。ファイル更新後、再起動で新しい証明書が読み込まれたかを指紋で確認できる。

`host_status` で `sections` を省略すると `system`、`cpu`、`memory`、`filesystems` を取得する。追加項目は `sections` で指定する。 要求した項目を一つも取得できなかった場合は、`COLLECTION_FAILED` の `section_errors` から失敗理由を確認できる。

```json
{
  "target": {"node_id": "対象ノードの ID"},
  "sections": ["swap", "network", "processes"]
}
```

| 項目 | 内容 |
| --- | --- |
| `swap` | Linux のスワップ有効状態と総量、使用量、空き容量（バイト）。 |
| `network` | 対象ノードから見たインターフェース名、稼働フラグ、MTU、IPv4・IPv6 のプレフィックス付きアドレス。`peer.share_addresses: false` のノードはピア向け応答でアドレスを空にする。 |
| `processes` | 対象から見えるプロセスの PID、名前、CPU 使用率、常駐メモリ。既定は CPU 使用率が高い順に最大 100 件。採取件数、読み取れなかった件数、打ち切りの有無を添える。 |
| `history` | 対象の CPU とメモリの直近 5 分間の履歴。既定は無効。[設定例](#cpu-とメモリの短期履歴) |
| `services` | 採取元の管理者が指定した OS サービスの状態。既定は無効。[設定例](#サービスの状態) |
| `storage` | マウント先、マウント元、ファイルシステムの種類、読み取り専用状態と、Linux から見えるディスク、パーティション、論理ボリューム。 |
| `clock` | 照会先の現在時刻、タイムゾーンの略称、UTC からのオフセット（秒）。 |

`sections` に `processes` を含めた場合は `process_sort`（`cpu` または `memory`）と `process_limit`（1〜100）を指定できる。採取元で全件を並べてから上位を返し、並び順を `sorted_by`、件数を絞ったかどうかを `truncated` に示す。メモリ順は `resident_bytes`（Windows はワーキングセット）を使う。取得できなかった値は末尾、同値は PID の昇順となる。

メモリ順には照会の入口・中継・対象のすべてで 0.0.40 以降が必要。旧版の経路で順序を確認できない場合は `UNSUPPORTED_PROCESS_SORT` を返す。CPU 順なら入口だけを更新しても件数を絞れる。

プロセスの CPU 使用率は約 1 秒間隔の 2 サンプルから計算し、1 コアを使い切ると 100% になる。計測中に起動したプロセスなど、差分を取れない場合は `cpu_percent` が `null` になる。同じ照会で `cpu` と `processes` を指定すると、計測区間が重なる。Docker では採取元コンテナから見えるプロセスとインターフェースが返る。

## CPU とメモリの短期履歴

「いまの負荷は数分前から続いているか」を調べるために、監視対象で **約 10 秒ごと、直近 5 分間、最大 30 点** の CPU 使用率と物理メモリを保持できる。既定は無効。通常の状態照会ができるピアから履歴も読めるようになるため、共有してよいホストで有効にする。

1. **監視されるホスト** の既存の `peer.json` にトップレベルの `"history": true` を追加する。`peer` と同じ階層に置き、既存の設定を残す。新規作成なら `hostmesh-mcp config example -history` を使える。
2. `hostmesh-mcp config check -config peer.json` で検査した上でピアを再起動する。対象の監視用 MCP で `server_config({})` を呼ぶと `history: true` を確認できる。単体で使う場合は MCP クライアントの引数を `["stdio","-history"]` にする。
3. 監視用 MCP の `host_status` に次の引数を渡す。自分自身なら `target` を省略する。`mesh_overview` で見つけたホストを指定するには、`target` に `{"node_id":"対象の ID"}` を使う。

```json
{"target":{"hostname":"nas"},"sections":["history"]}
```

`sections.history` の読み方を示す。

| 値 | 意味 |
| --- | --- |
| `enabled: false` | 対象側の設定が無効。照会しても採取は始まらない |
| `enabled: true`、`samples: []` | 採取開始直後など、まだ表示できる行がない |
| `samples[].observed_at` | 各行の UTC 時刻。古い順。最新値の時刻もここで確認する |
| `samples[].cpu.usage_percent` | 前の計測からのホスト全体の平均使用率。実際の区間は `sample_window_ms` |
| `samples[].memory` | その時点の `total_bytes` と `available_bytes` |
| `samples[].missing` | 値がない項目と理由。初回 CPU は `warming_up`、OS の制限などは `unavailable`。欠測をゼロ扱いしない |

最初の CPU 使用率を得るまで約 10 秒かかる。起動前のデータは取得しない。履歴は各ホストのメモリ内だけにあり、証明書の自動更新時には引き継ぐ。プロセスの終了やバイナリ更新で消える。標準の `host_status` と `mesh_overview` には履歴を含めない。

入口・中継・対象に v0.0.44 以降が必要。対応する中継は自分の履歴が無効でも取り次げる。旧版が経路上にいて `UNSUPPORTED_SECTION` になった場合は、`history` を外して現在値を照会できる。旧版の設定ファイルからは `history` 項目自体を省く。詳しくは `hostmesh-mcp help history`、[計測方法と欠測理由](DESIGN.md#短期履歴)、[エージェントによる設定](ADMIN.md#短期履歴の設定) を参照する。

## サービスの状態

例えば「Web サーバーが応答しないので、`web-01` の Caddy が停止したのか、再起動を繰り返しているのかを調べて」と依頼できる。まず **監視されるホスト** の `peer.json` で、共有してよいサービス名をトップレベルの `services` に指定する。次は Linux の例。既存の `peer` や `state_dir` はそのまま残す。

```json
{"services":["caddy.service","systemd-journald.service"]}
```

新規設定は `hostmesh-mcp config example -service caddy.service -service systemd-journald.service` でも生成できる。`-join`、`-mtls` と併用できる。既定のひな型は旧版でも読めるように `services` を省略する。

`hostmesh-mcp config check -config peer.json` で名前の形式を検査してからピアを再起動する。実在するかは照会時に判定する。名前と状態は監視用 MCP クライアントと、このホストを照会できるピアに返る。未設定または `[]` の場合は OS のサービス管理機能に問い合わせず、`configured: false` と空の `items` が返る。

| 対象 OS | 名前の例 | 取得範囲 |
| --- | --- | --- |
| Linux | `caddy.service` | systemd のシステムユニット。ユーザーユニットは対象外。テンプレートには `worker@1.service` のようにインスタンスを指定する。取得できる場合は `sub_state`、直近の `result`、自動再起動回数 `restarts` も返る。 |
| Windows | `EventLog` | Windows のサービス名を指定する。停止時は取得できれば `last_exit_code` も返る。 |
| macOS | `com.example.worker` | 実行プロセスの launchd ドメインで見えるラベル。待機・停止時には `inactive` と、取得できれば前回の `last_exit_code` を返す。 |

最大 16 件、各 1〜255 バイト。英数字と `_`、`.`、`@`、`:`、`-` が使え、Windows では名前の途中の空白も使える。重複、先頭の `-`、パス、ワイルドカードは不可。Linux では末尾の `.service` まで指定する。単体監視なら `hostmesh-mcp stdio -service caddy.service -service systemd-journald.service` のように起動する。実際の指定はローカルの `server_config.services` で確認できる。

監視用 MCP で次の引数を **`host_status`** に渡す。ローカルを調べる場合は `target` を省く。呼び出し側からサービス名を追加したり、サービスを起動・停止したりする操作はない。

```json
{"target":{"hostname":"web-01"},"sections":["services"]}
```

- `sections.services.items` の各行に `name` と `state` が入る。`active` は稼働、`inactive` は停止・待機、`failed` は失敗、`transitioning` は状態遷移中、`paused` は一時停止。要求に応じて起動するジョブでは待機が正常なこともある。再起動が続いているかは、時間を置いて `restarts` が増えるかを確認する。
- `missing` は照会範囲に見つからない状態。`unknown` の場合は `error_code` を確認する。systemd がない小型 Linux 機器など、管理機能に接続できないときは `section_errors.services` を確認する。サービスの稼働状態だけでは Web サイト自体の応答までは分からない。
- 入口・中継・対象ともに 0.0.42 以降が必要。`UNSUPPORTED_SECTION` の場合は対象と中継の版を確認し、更新前は `services` を外してほかの項目を照会する。手元では `hostmesh-mcp help services` で入力例を確認できる。

## OS とカーネル

`host_status` に `{"sections":["system"]}` を渡す。別ホストを調べる場合は `target` を指定する。

| フィールド | 内容 |
| --- | --- |
| `node.os` | OS の種類。Linux では `linux`。 |
| `sections.system.os_id` / `os_name` | ディストリビューションの ID と表示名。 |
| `sections.system.os_version` / `os_version_id` | ディストリビューションの表示用バージョンとバージョン ID。取得できる値を返す。 |
| `sections.system.kernel_release` | 実行中のカーネルのリリース番号。`uname -r` と同じ値。 |

Linux コンテナではディストリビューションはコンテナ内の情報で、カーネルはコンテナが使用しているもの。ディストリビューション情報がない場合は、対応するフィールドを省略する。

## ホストの時計

`host_status` に `{"sections":["clock"]}` を渡す。別ホストの時計を読む場合は `target` を指定する。`utc_time` と `local_time` は同じ瞬間を UTC と現地時刻で表した値。`timezone_abbreviation` と `utc_offset_seconds` は、採取元の MCP サーバープロセスで有効なタイムゾーンに従う。

## ストレージ一覧

`host_status` に `{"sections":["storage"]}` を渡す。別ホストを調べる場合は `target` にそのノードを指定する。

- `mounts` はマウント先とマウント元、ファイルシステムの種類、読み取り専用かどうかを返す。ネットワーク共有や `tmpfs` も含み、対応するブロックデバイスを確認できたマウントには `block_device_id` が付く。
- `block_devices` はディスク、パーティション、device-mapper（LVM や暗号化デバイスなど）、ソフトウェア RAID、ループデバイスを返す。取得できた容量、読み取り専用状態、パーティションの親やボリュームの下位デバイスも含む。未マウントのデバイスも対象になる。

空き容量を調べるには、既存の `filesystems` で設定済みパスを照会する。Linux コンテナではマウント一覧はコンテナから見える範囲になり、ブロックデバイス一覧はそのコンテナに公開された sysfs に従う。Windows ではボリュームとそのドライブ文字・ディレクトリマウントを返す。

## PID でプロセスを調べる

`process_status` に `{"pid":1234}` を渡すと、接続先 MCP サーバーのローカルプロセスの名前、CPU 使用率、常駐メモリ、取得できる場合は `process_identity` を返す。CPU 使用率順の上位 100 件に入らない PID も照会できる。

## ローカルプロセスの終了

監視用 MCP で `process_kill` を許可するには、Linux で `hostmesh-mcp stdio -allow-process-kill` を起動するか、`serve` の設定のトップレベルに `"allow_process_kill": true` を追加する。MCP クライアントの引数なら `"args": ["stdio", "-allow-process-kill"]` を指定する。`server_config` の `allow_process_kill` で実効値を確認できる。

`process_kill` は破壊的な書き込みツールとして通知し、接続先 MCP サーバー上のローカルプロセスにのみシグナルを送る。メッシュの別ホストには転送しない。管理用の `hostmesh-mcp mcp` と `admin` は別途、管理権限を持つ。

`process_status` またはローカルの `host_status` のプロセス一覧から対象の `pid` と `process_identity` をコピーする。次の例の値を対象のプロセスに合わせて置き換える。

```json
{"pid": 1234, "process_identity": "一覧で取得した識別子", "signal": "TERM"}
```

`signal` の既定値は `TERM`。強制終了するには `KILL` を明示する。`signal_sent: true` は OS がシグナル送信を受け付けたことを示す。終了したかはプロセス一覧で確認する。PID 1 と MCP サーバー自身への送信は拒否する。送信には実行ユーザーの OS 権限と Linux の pidfd 対応が必要。

## テスト

```sh
go test ./...
go test -race ./internal/peer ./internal/state
HOSTMESH_MCP_DOCKER_TEST=1 go test -v ./cmd/hostmesh-mcp -run '^TestDockerRelay$' -count=1
HOSTMESH_MCP_SCALE_TEST=1 go test -v ./internal/peer -run '^TestMesh100$' -count=1
```

通常のテストはループバック TCP と一時ディレクトリを使う。Docker 試験はローカルの Docker Engine を使い、A と B の TCP を 2 つの独立したブリッジで分離して C 経由の照会と再起動後の復旧を確認する。[100 台の試験](TESTING.md#100-台での検証)ではメモリ内 gRPC でフルメッシュと単一中継を確認し、Linux では独立した 100 プロセスの TCP 照会も検証できる。実バイナリでプロセス試験を繰り返すには、絶対パスを `HOSTMESH_MCP_TEST_BINARY` に設定して `go test -count=1 ./cmd/hostmesh-mcp` を実行する。

ピアの型を変更した場合は、`protoc` 36.2、`protoc-gen-go` v1.36.12、`protoc-gen-go-grpc` v1.6.0 を使う。

```sh
protoc -I . --go_out=paths=source_relative:. --go-grpc_out=paths=source_relative:. proto/*/peer/v1/peer.proto
```

[設計](DESIGN.md) と [テスト設計](TESTING.md) に対応 OS、ピア接続、mTLS、更新の検証手順を記載している。

## ライセンス

hostmesh-mcp は [MIT License](LICENSE) で配布する。依存ライブラリのライセンスと著作権表示は各リリースの `THIRD_PARTY_NOTICES.txt` に収録している。
