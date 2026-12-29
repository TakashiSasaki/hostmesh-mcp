# hostmesh-mcp システム設計

v0.0.44 の設計を基に、ホストの状態を誰が採取し、どこを通して返し、何を保存するかを説明する。想定規模は 1 メッシュ約 100 ノード。1 ノードは 1 つのピア ID と状態ディレクトリを持つ監視サービスを指す。通常は 1 ホストに 1 ピアを置き、複数のネットワークを同じピアで扱う。

**CA を担当するホストは管理者が指定する。リーダー選出は行わない。** ピアは参加先からほかのノードを学習し、mTLS で証明書の自動更新を使うときは発行局への経路も学習する。CA に接続できない間も、有効な証明書で相互認証できるピアは照会を続けられる。

| 調べたいこと | 設計 | 設定・検証 |
| --- | --- | --- |
| 1 台、片方向接続、共通中継の違い | [構成と責務](#構成と責務)・[接続構成](#接続構成) | [2 台を接続する](README.md#2-台を接続する) |
| NIC が複数ある場合の待受と監視 | [複数の NIC と VPN](#複数の-nic-と-vpn) | [LAN と VPN の設定例](README.md#lan-と-vpn-を併用する) |
| 参加先を変えても同じ相手を見つけられる理由 | [ホストの識別と台帳](#ホストの識別と台帳)・[ホスト間プロトコル](#ホスト間プロトコル) | [100 台での試験](TESTING.md#100-台での検証) |
| 監視クライアントが読める値と操作権限 | [MCP のツール](#mcp-のツール)・[認証と認可](#認証と認可) | [操作例](README.md#状態照会) |
| 何分前までの CPU とメモリが分かるか | [短期履歴](#短期履歴) | [履歴の有効化](README.md#cpu-とメモリの短期履歴) |
| CA の場所、鍵の持ち主、更新経路 | [CA の配置と信頼関係](#ca-の配置と信頼関係)・[証明書の更新経路](#証明書の更新経路) | [CA の運用](CA.md) |
| どのプロセスを起動するか、何を引き継ぐか | [ローカル管理用 MCP](#ローカル管理用-mcp)・[配布と更新](#配布と更新) | [管理 CLI](OPERATIONS.md)・[管理 MCP](ADMIN.md)・[更新](UPDATING.md) |
| 障害の影響と切り分け | [障害時の挙動](#障害時の挙動)・[実装とテストの対応](#実装とテストの対応) | [テスト設計](TESTING.md) |

## 構成と責務

```mermaid
flowchart TB
    agent["監視クライアント"] -->|"ループバック HTTP /mcp"| api
    admin["管理者・管理エージェント"] -->|"CLI・管理用 STDIO"| manage["設定・起動・停止"]
    subgraph A["ホスト A の serve"]
        api["MCP ツール"] --> routes["名前解決と経路選択"]
        routes --> local["OS 採取・短期履歴"]
        routes <--> dir["ピア台帳"]
        routes <--> link["ピア接続"]
    end
    manage -.->|"設定・起動管理"| api
    link <-->|"gRPC Link"| peer["ホスト B の serve"]
    peer --> sample["B の OS 採取・短期履歴"]
    link <-->|"gRPC Link"| other["その他のピア"]
```

監視の入口、ピア間の配送、認証局、マシン上の管理には別々のインターフェースを使う。MCP で受けた `host_status` は型付きの照会に変換する。ピア間で MCP セッションを開いたり、相手にコマンドを実行させたりする処理はない。

| 起動方法 | 主な責務 | ネットワークと寿命 |
| --- | --- | --- |
| `hostmesh-mcp stdio` | このホストの監視。メッシュに参加しない | MCP クライアントと標準入出力で接続。プロセスごとに独立 |
| `hostmesh-mcp serve -config peer.json` | 1 ピアとして採取、台帳同期、要求の配送。中継は任意 | 監視用 HTTP、ピアの待受、外向き接続を個別に設定。HTTP を無効にしてもピアとして応答できる |
| `hostmesh-mcp ca serve -config mesh-ca/online/ca.json` | 登録済みノードの証明書更新を審査し署名 | 既定 `127.0.0.1:9443` の HTTPS。専用台帳を使う。ピアの発見には参加しない |
| `hostmesh-mcp mcp` | ローカルの設定、CA 管理、サービスの運転、更新 | 管理者用 STDIO。セッション内で起動したサービスは終了時に停止 |
| `hostmesh-mcp admin …` | 管理ツールの一覧、説明、単発呼び出し | CLI で設定や証明書の管理操作を実行。常駐には各サービスのコマンドを使う |
| `hostmesh-mcp supervise -config updater.json` | Linux の子ピアの監督、バイナリ更新、復旧 | 親が固定パスの `serve` を管理。OS 起動時の親の開始は init が担当 |

監視用の `stdio` と `serve` は共通のツール定義と採取処理を使う。`mcp` は管理用の別サーバーである。通常の運転に管理 MCP の常駐は不要。単体監視にもピア間の平文接続にも CA は要らない。

### 問い合わせの流れ

1. エージェントは `host_list` で接続先から見えるホストを調べる。同名の候補があれば IP または `node_id` で絞る。
2. `host_status` を受けた入口は対象を 1 つの ID に確定し、ローカル、直結、共通中継の順で経路を決める。
3. 採取元は自分の OS 権限で指定項目を読む。`history` は自分のメモリから取り出す。採取結果を全ノードに配信する処理はない。
4. 応答で `node.node_id`、`route`、`observed_at`、`sections`、`section_errors` を確認する。`mesh_overview` は入口がこの手順を複数台に並行して実行する。

## 接続構成

各プロセスは自分の状態を採取できる。単体モードは `stdio` で動かす。複数台では常駐モードを使い、MCP 受付、ホスト間の接続待ち受け、中継を配置ごとに有効にする。MCP 受付には公式 Go SDK の Streamable HTTP で `/mcp` を提供する。ホスト間には専用の gRPC 双方向ストリームを使う。接続を開始した側と受けた側の両方が、そのストリーム上で状態の採取を依頼できる。 [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) [MCP のトランスポート](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports) [gRPC Go のストリーミング](https://grpc.io/docs/languages/go/basics/#bidirectional-streaming-rpc)

| 到達条件 | ホスト間の設定 | A から B への照会 |
| --- | --- | --- |
| A から B の待ち受けにだけ到達できる | B は待ち受けを有効にし、接続アドレスを共有する。A が発見して接続する。 | A が開いたストリームを使う |
| B が A への外向き接続だけ開始できる | A は待ち受けを有効にし、接続アドレスを共有する。B が発見して接続する。 | B が開いたストリームを A から B に使う |
| A と B の直接接続が遮断され、両方とも C に接続できる | C は待ち受けと中継を有効にする。A と B は C を発見して接続し、許可された中継として使う。 | C が B への照会を取り次ぐ |

待ち受けと外向き接続は同じプロセスで併用できる。各ペアの少なくとも一方に接続を開始できる向きがあれば、接続先を学習し、認証と接続が許可されたペアは直結できる。直結が確立するまで、または経路障害が起きたときは、許可した共通の中継を使う。中継は自分に直接接続中の対象へ取り次ぐ。複数の中継が使える場合は ID 順で選ぶ。

```mermaid
sequenceDiagram
    participant U as MCP クライアント
    participant A as ホスト A
    participant C as ホスト C<br/>中継
    participant B as ホスト B
    A->>C: A が双方向ストリームを開く
    B->>C: B が双方向ストリームを開く
    U->>A: host_status で B を指定
    A->>C: B の状態を要求
    C->>B: B が開いたストリームで採取を依頼
    B-->>C: B が採取した結果
    C-->>A: B の結果
    A-->>U: B の状態と採取時刻
```

ファイアウォール越しのライブ照会には、外側から内側へのデータも流せる確立済みの接続が必要になる。gRPC を通す経路では HTTP/2 の双方向ストリーミングとアイドルタイムアウトを実環境で確認する。データ自体が一方向にしか流せない回線ではライブ照会できない。

100 台すべてが直結できる場合は 1 ペアにつき 1 接続で 4,950 接続、各ホストに 99 接続となる。中継役 1 台だけが待ち受け、ほかのピアがそれぞれその中継を信頼する配置では、残り 99 台からの 99 接続で全台間を照会できる。中継の停止中は、ローカル照会と確立済みの直結照会が使える。

## 複数の NIC と VPN

**1 台につき 1 ピアで、OS から見える複数の NIC を扱う。** 同じピアに LAN と VPN のどちらから接続しても、台帳と監視対象は 1 件。NIC を増やしても OS の CPU、メモリ、プロセスや履歴の採取単位は増えない。独立した複数のピアを同じホストに起動すると、その数だけ別のノードとして集計される。

```mermaid
flowchart TB
    lan["ピア L"] <-->|"LAN"| eth["192.0.2.60:7443"]
    vpn["ピア V"] <-->|"VPN"| tun["100.100.0.60:7443"]
    subgraph host["ホスト A"]
        eth <--> a["1 つの serve<br/>共通の node_id"]
        tun <--> a
        a --> stats["ホスト全体の採取値と履歴"]
    end
```

| 用途 | 参照する値 | 更新と制約 |
| --- | --- | --- |
| 監視クライアントの接続 | `mcp_listen` | ループバックのみ。LAN や VPN にピア用の待受を広げても変わらない |
| 他ピアからの着信 | `peer.listen` | 1 つの TCP 待受アドレス。省略すると発信のみ。特定 IP またはワイルドカードを選ぶ |
| 他ピアからの接続候補 | `peer.advertise` | 管理者が最大 16 件の `host:port` を明示。アドレスやポートの自動推定、NAT の自動設定は行わない |
| 初期参加時の発信 | `peer.seeds` または証明書内シード | 最大 16 件。参加後は台帳で知った別のノードにも接続を試みる |
| ホスト名の重複の解消 | `host_list.hosts[].addresses` | 起動時と約 30 秒ごとに OS の IP を再取得。通常はプライベート IP、VPN の IP、IPv6 ULA も含む。ループバック、リンクローカル、マルチキャストは除外 |
| 実際の NIC とその状態の監視 | `host_status` の `network` | 要求時に採取。ループバックや OS が公開する仮想 NIC を含む。名前・インデックス・MTU・状態・プレフィックス付きアドレスを返す |

具体例は [LAN と VPN を併用する](README.md#lan-と-vpn-を併用する) を参照する。VPN だけに着信を許すなら VPN の IP で待ち受ける。ワイルドカードで待ち受けると、広告していないアドレスからも接続を受け得る。受信を許可するインターフェースと送信元はファイアウォール等で制限する。発信は OS の経路選択に従う。`peer.listen` で発信元 NIC は固定されない。

**候補の切り替え**

台帳の接続先は重複を除き文字列順に保持する。既知のノードへの接続を試みるとき、ある候補で接続が成立しなければ次を試す。設定順で優先度は指定できず、応答時間の比較や帯域の合算も行わない。稼働中の接続が切れれば再接続時に候補を再評価する。個々の TCP 接続を別の NIC に移す機能はない。通信が途絶えたまま OS がすぐに切断を通知しない場合は、最後の受信から 90 秒の無通信期限を経て再接続に移る。[片側回線を停止したときの実測](TESTING.md#接続中に片方の回線を切る試験)を参照する。`route.kind` が表すのはピア間の論理経路であり、使用した NIC や VPN 内部の中継経路は示さない。

**アドレスが多い場合**

台帳は受信側の上限に合わせて、重複を除いた最大 64 個の IP を送る。超過時はローカルに存在し、かつ `peer.advertise` に IP リテラルで明示したものを優先し、残りは文字列順で選ぶ。DNS 名を解決して加えたり、NAT の外側の IP をローカルに追加したりしない。台帳にない IP は `target.ip` に使えないため、必要なら `node_id` で選ぶ。`network` にこの 64 件の上限は適用しない。ピア応答全体のサイズ上限は適用される。

`peer.share_addresses: false` にすると自ノードの台帳用 IP 一覧とリモート照会の NIC アドレスを空にする。監視元がそのホスト自身であれば `network` のアドレスを読める。NIC 名と明示した接続先は引き続き相手に見える。停止中の NIC に OS が IP を残す場合もあるため、台帳に IP があることだけでは疎通を判定できない。VPN の再接続や DHCP 更新で IP が変わっても、設定中の待受・広告・証明書の SAN は書き換わらない。

[台帳用 IP の選択](internal/state/store.go)・[NIC の採取](internal/status/network.go)・[接続の試行](internal/peer/discovery.go)・[試験](TESTING.md#複数-nic-と接続先の切り替え)

## ホストの識別と台帳

### 名前からノードを選ぶ

| 項目 | 誰が決めるか、何に使うか |
| --- | --- |
| `node_id` | 小文字の UUID v4。新しい平文ピアでは初期化時に生成する。新しい mTLS ピアでは管理者が承認した証明書の URI SAN から採用する。既存台帳と証明書の ID が異なると起動を拒否する |
| `hostname` | 採取元の [os.Hostname](https://pkg.go.dev/os#Hostname) の値。大文字と小文字を区別せず比較する |
| `os` | `runtime.GOOS`。Linux は `linux`、Windows は `windows`、macOS は `darwin` |
| `addresses` | 共有が許されたインターフェースの IP。一意のホスト名だけでは識別できないときの補助情報 |
| `peer_endpoints` | 発信候補となる `host:port` の一覧。NAT・閉域網ではほかのピアから到達できるアドレスを管理者が `peer.advertise` で指定する |
| `revision` | 自分のレコードを更新したときに増える番号。ネットワーク全体に共通の通し番号はない |

`target` の省略で入口自身、`{"hostname":"build"}` で名前、`{"hostname":"build","ip":"192.0.2.32"}` で名前と IP を照合する。候補が複数なら `AMBIGUOUS_HOST` と候補一覧、ゼロなら `HOST_NOT_FOUND` を返す。同一ホストに複数ピアがある場合などは `{"node_id":"…"}` を単独で指定する。解決は入口の台帳上で行い、配送中は確定済みの ID を使う。[解決処理](internal/service/service.go)

### 状態ファイルと所有者

| 場所 | 内容と更新の契機 |
| --- | --- |
| `state_dir/state.json` | 自分の ID、既知ノードのレコードと更新番号、認証モード、mTLS の署名と証明書チェーン。採取値や秘密鍵は保存しない |
| `state_dir/state.lock` | 同じ台帳を複数プロセスが同時使用するのを防ぐ OS ロック。ファイルが存在するだけでは使用中かは判断できない |
| ピアのメモリ | 現在の接続、到達性、更新経路、最終確認時刻、未完了の要求、有効時の短期履歴。プロセスを終了すると消える |
| CA 側の `state/registry.json` | 承認した公開鍵の指紋、登録プロファイルと失効情報。CA の `state_dir` 配下。通常ピアへの配布や同期は行わない |

`state_dir` の既定は OS のユーザー設定ディレクトリ以下の `hostmesh-mcp/state`。[OS 別のパス](INSTALL.md#既存環境からの更新)を参照する。`stdio` と `serve` の同時起動や同一機器の独立したピアには別々のディレクトリを使う。mTLS の並行起動では証明書・ノード ID も別々に用意する。通常の更新で再起動するときは同じ台帳と固定ポートを引き継ぐ。

[台帳](internal/state/store.go)の更新は、ロック中に同じディレクトリに一時ファイルを書き、同期してから置換し、成功後にメモリ上の版を切り替える。読み取りに失敗した既存台帳を無条件に新規作成し直す処理はない。mTLS の台帳を `stdio` がローカル専用で開く場合、ほかのノードの情報は公開しない。

### 参加から収束まで

1. 新規メッシュでは少なくとも 1 台で `peer.listen` を設定する。参加側の初期接続先は `peer.seeds`、省略時は自分の検証済み証明書の拡張に入ったシードを使う。空配列を明示すると証明書の候補も使わない。起動には監視 HTTP、ピア待受、有効なシードのうち少なくとも 1 つが必要。起動後はシードがなくても台帳に記録済みの接続先や着信を使える。監視 HTTP も待受も無効な発信専用ピアには、台帳があってもシードが必要。
2. `Hello` の交換が成功すると、相手のレコードを取り込む。変更はまとめて通知し、30 秒ごとに自ホストの情報も再取得する。各リンクで `Inventory` に ID、更新番号、レコードのハッシュを載せる。
3. 未知の ID と新しい版を `RecordRequest` で要求し、`Records` を検査して取り込む。自分のレコードを他者から上書きすることはできない。同じ更新番号で内容が異なる場合は競合をログに残す。拒否した ID は取り込まず、mTLS のレコードには署名検証も行う。
4. 更新を次の隣接ピアに伝える。発見した未接続ノードには広告された接続先を順に試す。再試行は宛先ごとに管理し、失敗のたびに待ち時間の上限を 1 秒から最大 30 秒まで倍増し、各回はその半分以上の範囲でランダムに待つ。
5. 同じ通信方式、信頼関係、到達条件の下で接続網がつながり続けると、どのシードから入っても同じ参加情報が伝わる。分断時は各側の台帳で動き、再接続後に差分を交換する。`deny_nodes`、期限切れ、競合があれば見える集合は異なる。平文での切断だけで台帳から自動削除されることはない。

台帳に載ること、ライブ照会できること、証明書更新の経路があることは別々の状態である。例えば A–B–C–D とだけ接続している場合、A は D を知っていても通常の状態照会では D に届かない。一方、更新の中継を許可した B・C と出口 D は A の証明書更新に使える。

## ホスト間プロトコル

[protobuf 定義](proto/hoststatus/peer/v1/peer.proto)の v1 は gRPC の双方向 RPC `Peering.Link(stream Frame) returns (stream Frame)` を使う。MCP のプロトコル版、ピアのプロトコル版、製品バージョンは独立している。

| フレーム | 送受信の契約 |
| --- | --- |
| `Hello` | 最初の 1 フレーム。発信側が生成した `link_id`、版 1、自ノードのレコード、サポートする `sections` を交換する |
| `Heartbeat` | アイドル中の接続を維持する。有効なフレームを受け取ると無通信タイマーを戻す |
| `Inventory`、`RecordRequest`、`Records` | 台帳の差分を交換する。各ノードの情報をほかの接続にも伝える |
| `Reachability` | 通常中継の直結先 `connected_ids` と、更新専用の `renewal_path` を別フィールドで広告する |
| `StatusRequest` | `id`、`target_id`、`sections`、`timeout_ms`、必要に応じて `origin_id`、`process_sort`、`process_limit` を渡す |
| `StatusResponse`、`Cancel` | 接続と要求 ID で結果を対応付ける。成功時の `result_json` は `host_status` と同じ型。失敗時はコード・説明・項目別エラーを渡す。上流のキャンセルを下流に伝える |
| `RenewalStream` | 更新ごとの ID と `open`、`data`、`close` で、既存リンク上に発行局との TLS 通信を通す |

両側から発信して同じペアに複数の `Link` がある場合、発信側のノード ID、次に `link_id` の順で小さい接続を残す。切断後の後処理は登録中の接続と同一かを確認する。送受信と採取は別の goroutine で進み、採取の待機中も接続の処理を進められる。

### 状態照会の配送と上限

- 自分宛てなら入口が採取する。直結があれば先に使い、直結がない場合と期限内の `UNREACHABLE` の場合に共通中継を探す。権限エラーや未対応項目で別経路を試すことはない。
- 入口が `peer.trusted_relays` に登録し、到達性の広告が新しい共通中継のうち、ID が最小の 1 台を選ぶ。中継は `peer.relay: true` で、対象と直結している必要がある。対象側でも同じ中継を `trusted_relays` に入れる。
- 中継は受信リンクから発信元 ID を取り、新しい要求 ID と `origin_id` で対象に渡す。受信側は自分宛てか、中継を信頼しているか、発信元を拒否していないかを確認する。通常の照会をさらに転送することはできない。
- 接続時の `Hello.sections` は機能の対応可否を示す。採取設定を無効にした中継でも対応する要求は通せる。旧版が `services` または `history` に未対応なら、その項目を含む照会全体に `UNSUPPORTED_SECTION` を返す。

| 実装上の境界 | 値 | 超過・障害時の扱い |
| --- | --- | --- |
| 発信の同時試行数、ハンドシェイク期限 | 8、3 秒 | 失敗した宛先は待って再試行 |
| ハートビート、無通信期限 | 30 秒、90 秒 | 期限切れの接続を閉じる。通常中継の到達性広告も 90 秒未満のものだけを使う |
| 1 フレーム、送信待ち | 1 MiB、64 件 | 大きすぎる状態応答は `RESULT_TOO_LARGE`。送信キューが満杯になるとリンクを閉じる |
| 1 回の状態照会 | 最大 5 秒 | 中継でも同じ残り時間を使う。送信待ちの時間を差し引き、期限切れは `DEADLINE_EXCEEDED` |
| 1 リンクの要求、1 ピアの作業 | リンクの送受信各 16 件、採取と通常中継は各 16 件 | 実行枠不足は `BUSY`。切断時に待機中の照会は経路エラー |
| インベントリとレコード要求 | 1 回に最大 512 版、128 レコード | 小分けに送信。合計ノード数の上限を表す値ではない |

実装は [接続管理](internal/peer/peer.go)、[リンク](internal/peer/link.go)、[発見](internal/peer/discovery.go)、[中継](internal/peer/relay.go) に分かれている。

## MCP のツール

| ツール | 入力 | 結果 |
| --- | --- | --- |
| `server_config` | `{}` または `{"include_certificate":true}` | 接続中のサーバーが実際に使用する設定。mTLS ではローカルのリーフ証明書の要約と、明示時に PEM を返す。 |
| `server_version` | `{}` | MCP の接続先サーバー名と、起動ログおよび `serverInfo.version` と同じ製品バージョン。 |
| `host_list` | `{}` | 閲覧できるホストの ID、名前、OS、IP、接続状態、経路、最終確認時刻。照会元自身を `is_local` で示す。mTLS では検証済みレコードの期限 `record_valid_until` が付く。 |
| `mesh_overview` | 省略可能な `targets`、`connected_only`、`sections`、`top`。[入力例](README.md#メッシュの一括照会) | 既知のホストを一括照会した `hosts` と全対象の集計 `summary`。 |
| `host_status` | `target` を省略するとローカル。指定する場合は `{"node_id":"…"}` または `{"hostname":"build","ip":"192.0.2.32"}`。`sections` を省略すると`system`、`cpu`、`memory`、`filesystems`を採取する。 | 対象ホスト、採取時刻、照会経路、要求された項目の値、項目ごとの採取エラー。 |
| `process_status` | ローカルの `pid`。 | 1 プロセスの名前、CPU 使用率、常駐メモリと `process_identity`。 |
| `process_kill`（Linux で許可した場合のみ） | `process_status` またはローカルの `processes` 一覧から取得した `pid` と `process_identity`。任意の `signal` は `TERM`（既定）または `KILL`。 | OS が受け付けたシグナルと対象 PID。 |

`server_config`、`server_version`、`host_list`、`mesh_overview`、`host_status`、`process_status` に `readOnlyHint: true` を設定する。`process_kill` は `readOnlyHint: false`、`destructiveHint: true` とする。成功時は出力スキーマに沿った `structuredContent` と互換用のテキストを返す。`HOST_NOT_FOUND`、`AMBIGUOUS_HOST`、`UNREACHABLE`、`DEADLINE_EXCEEDED` などの照会エラーは、対応するコードを含む `isError: true` のツール結果にする。`HOST_NOT_FOUND` は照会元の台帳で該当する対象を見つけられなかったこと、`UNREACHABLE` は対象への経路を利用できなかったことを示す。 [MCP のツール仕様](https://modelcontextprotocol.io/specification/2026-07-28/server/tools) [Go SDK のツール注釈](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk/mcp#ToolAnnotations)

`mesh_overview` は入口の MCP サーバーが台帳を読み、すべての指定を検証した後、既存の単体照会を並列に行う。`targets` は 1〜100 台で、重複・曖昧な名前は拒否する。省略時は既知の全台とし、`connected_only` で絞った後でも 100 台を超える場合は採取前に拒否する。各ピアには 1 台分の照会だけが届く。未接続のノードは照会せず、採取中の経路変更や部分失敗もホストごとに記録する。

CPU は約 1 秒のサンプルなので 100 台を並列度 8 で採取すると最低約 13 秒かかる。各照会の期限は 5 秒、一括処理は 20 秒、HTTP 書き込みは 30 秒とする。一括照会の処理中に同じ入口に届いた追加の一括照会は `BUSY` となる。期限に達したら受信済みの結果を残し、未完の行に `DEADLINE_EXCEEDED` を返す。OS の呼び出しが中断できず採取が残った場合は、終了までそのノードの実行枠を確保する。次の一括照会ではそのノードに `BUSY` を返し、空き枠でほかのノードの照会を続ける。

`process_kill` は Linux のローカル操作とする。監視用 STDIO では `-allow-process-kill`、ループバックの HTTP では `allow_process_kill` が有効な場合に登録する。プロセスの識別子にはノード ID、OS の起動 ID、PID 名前空間、PID、プロセスの開始時刻を使う。操作時は対象の pidfd を開き、識別子を照合したうえでその pidfd にシグナルを送る。識別子の不一致、送信権限の不足、PID 1 とサーバー自身への操作はエラーにする。ピア間の RPC は状態照会を扱う。 [Linux の pidfd](https://man7.org/linux/man-pages/man2/pidfd_open.2.html) [pidfd によるシグナル送信](https://man7.org/linux/man-pages/man2/pidfd_send_signal.2.html)

macOS 版と Windows 版では、`stdio` と HTTP の両方で `process_kill` を登録しない。`allow_process_kill` の値によらず適用する。読み取り専用の `process_status` と `host_status` の `processes` セクションは提供対象とする。

たとえば A の `host_status` に `{"target":{"hostname":"build","ip":"192.0.2.32"},"sections":["memory"]}` を渡すと、B が採取した値を返す。

```json
{
  "node": {
    "node_id": "4ce34e19-8ab1-4cd7-bad9-89119a11542b",
    "hostname": "build",
    "os": "windows",
    "addresses": ["192.0.2.32"],
    "revision": 1
  },
  "observed_at": "2026-11-24T12:00:00Z",
  "route": {
    "kind": "relay",
    "relay_node_id": "a5affd92-2da7-4293-a0c5-3c26f98f8d05"
  },
  "sections": {
    "memory": {"total_bytes": 8589934592, "available_bytes": 5368709120}
  },
  "section_errors": {}
}
```

`route.kind` は `local`、`direct`、`relay` のいずれか。Tailscale を使う場合も `direct` は対象との直接の `Link`、`relay` は第三の `hostmesh-mcp` が照会を取り次いだことを示す。`observed_at` は対象ノードでの採取時刻を示す。`host_list` の `last_seen_at` は直結または許可済み中継を通じて対象の接続を確認した最終時刻とする。接続状態は照会元から見た `connected`、`disconnected`、`unknown` で表す。台帳同期で存在だけを知ったノードの接続状態は `unknown` とする。

## 3 OS 共通の採取項目

ツール名、引数、出力スキーマ、単位を 3 OS でそろえる。採取処理は対象ノードで動かし、各 OS の API から共通の結果型へ変換する。`node.os` は取得項目にかかわらず付ける。

| 項目 | 公開する値と定義 |
| --- | --- |
| `system` | OS が示す起動からの経過秒数 `uptime_seconds` と、実行バイナリのアーキテクチャ `process_arch`、採取元の `server_version`。`process_arch` は `runtime.GOARCH` の値。取得できる場合は OS の ID、名前、表示用バージョン、バージョン ID、カーネルのリリース番号も返す。 |
| `cpu` | OS が提供する CPU 時間カウンターを一定区間で測った集計使用率 `usage_percent` と測定区間 `sample_window_ms`。`logical_cpus_available` は `runtime.NumCPU()` が返す、起動時にこのプロセスが使える論理 CPU 数。 [gopsutil の CPU 採取](https://pkg.go.dev/github.com/shirou/gopsutil/v4/cpu#PercentWithContext) [Go の runtime.NumCPU](https://pkg.go.dev/runtime#NumCPU) |
| `memory` | 物理メモリの `total_bytes` と `available_bytes`。利用可能量の算出方法は OS によって異なる。たとえば Linux はカーネルの `MemAvailable`、macOS の gopsutil は空きと非アクティブのページ数、Windows は `GlobalMemoryStatusEx` の可用物理メモリを使う。 [Linux の実装](https://github.com/shirou/gopsutil/blob/v4.26.10/mem/mem_linux.go) [macOS の実装](https://github.com/shirou/gopsutil/blob/v4.26.10/mem/mem_darwin.go) [Windows の実装](https://github.com/shirou/gopsutil/blob/v4.26.10/mem/mem_windows.go) |
| `filesystems` | 管理者が設定したローカルの絶対パスごとに `path`、`total_bytes`、`available_bytes` を返す。パスの例は Windows の `C:\`、macOS や Linux の `/`。容量の扱いは予約領域やクォータも含めて OS に従う。Windows は呼び出し元に利用可能な空き容量を使う。 [Windows の容量 API](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-getdiskfreespaceexw) |

採取に失敗した項目はエラーを返し、取得できた値はそのまま返す。要求した項目を一つも採取できなかった場合は `COLLECTION_FAILED` を返し、エラー内の `section_errors` に項目ごとの理由を含める。共通の基本項目は上の項目とホスト情報。サービス管理、OS のイベントログ、cgroup、inode、UNIX のロードアベレージは、OS 固有の意味や API を持つ。

CPU とメモリには `gopsutil/v4` の `cpu` と `mem` を使う。稼働時間とディスク容量は、OS の読み取り API を呼ぶ小さな実装に分ける。確認した gopsutil v4.26.10 では、Windows の `disk` の初期化はレジストリ設定の変更を試み、`host` が取り込む `process` の初期化はデバッグ権限の有効化を試みる。採取の依存先はパッケージの初期化も含めて確認する。 [gopsutil v4](https://github.com/shirou/gopsutil) [Windows の disk 実装](https://github.com/shirou/gopsutil/blob/v4.26.10/disk/disk_windows.go#L66) [Windows の host 実装](https://github.com/shirou/gopsutil/blob/v4.26.10/host/host_windows.go) [Windows の process 実装](https://github.com/shirou/gopsutil/blob/v4.26.10/process/process_windows.go#L192)

Linux の `system` は `/etc/os-release` の `ID`、`NAME`、`VERSION`、`VERSION_ID` を読む。ファイルがなければ `/usr/lib/os-release` を使う。名前は `PRETTY_NAME`、表示用バージョンは `VERSION_ID` でも補える。カーネルのリリース番号は `uname(2)` から採取する。メタデータのないコンテナではディストリビューションの項目を省略する。 [os-release の仕様](https://www.freedesktop.org/software/systemd/man/latest/os-release.html) [Linux の uname(2)](https://man7.org/linux/man-pages/man2/uname.2.html)

### 追加の採取項目

`host_status` で `sections` を明示した場合、`swap`、`network`、`processes`、`storage`、`clock`、`services`、`history` を選べる。対象ピア自身が採取し、直結または許可済み中継で返す。`network` はピア接続の接続先情報に加え、対象ノードのローカルインターフェースごとの状態とアドレスを取得する。`peer.share_addresses: false` は台帳のアドレス広告と、ピア向けのインターフェース応答の両方に適用する。

### OS サービスの監視

`services` は明示的な要求がある場合だけ、採取元で設定された名前を設定順に最大 16 件返す。名前は起動時に検証し、照会 RPC で名前やコマンドを受け取る経路は設けない。既定は無効。台帳にはサービス名を含めない。各リンクで相手の `Hello.sections` を確認し、非対応の中継・採取元があれば `UNSUPPORTED_SECTION` を返す。

- Linux は [systemd のユニット状態](https://www.freedesktop.org/software/systemd/man/latest/org.freedesktop.systemd1.html) を `systemctl --system show` で一括照会する。別名に対応し、ユニット定義の読み込み状態と稼働状態を分けて判定する。
- Windows はローカル SCM に接続し、各サービスに対して `SERVICE_QUERY_STATUS` だけを要求する。[QueryServiceStatusEx](https://learn.microsoft.com/en-us/windows/win32/api/winsvc/nf-winsvc-queryservicestatusex) の停止状態と終了コードを使う。[1077](https://learn.microsoft.com/en-us/windows/win32/debug/system-error-codes--1000-1299-) は OS 起動後に未起動のため `inactive` とする。
- macOS は [launchctl list](https://keith.github.io/xcode-man-pages/launchctl.1.html) の PID・終了状態・ラベルの表から設定済みラベルだけを選ぶ。PID がないジョブは `inactive` とする。別ドメインは対象外。

同一採取元のサービス照会は同時に 1 回、採取用コンテキストの期限は 2 秒。Linux と macOS ではシェルを使わず固定パスのコマンドを 1 回起動し、標準出力の取り込みは最大 1 MiB に制限する。プロセスの引数、環境変数、管理コマンドの生出力を応答に含めない。

### プロセスの採取

`processes` は PID とプロセスの開始時刻を比較して CPU 時間の差分を取り、1 コアを 100% とする。差分が取れないプロセスは CPU 使用率を `null` にする。名前、PID、常駐メモリと、取得できる場合はプロセスの識別子 `process_identity` を返す。`cpu` も指定された照会では両方のサンプルを並行して採取する。

`StatusRequest` の `process_sort` と `process_limit` は入口・中継・採取側で検証する。`processes` を含む場合だけ指定できる。採取側は全件を CPU 使用率（既定）か常駐メモリの降順に並べてから 1〜100 件（既定 100 件）に絞り、結果に `sorted_by` を付ける。旧版のピアや中継では指定が失われる場合がある。`sorted_by` がない応答は従来の CPU 順として扱い、必要なら受信側で件数を絞る。要求と順序が一致しない場合は `UNSUPPORTED_PROCESS_SORT` を返し、CPU 順の上位 100 件からメモリ順位を推測しない。

### スワップ、時計、ストレージ

`swap` は Linux と macOS のスワップ総量・使用量・空き容量をバイトで返す。Windows では各ページファイルの使用量と空きを合算し、個別の名前・容量・使用量を `page_files` に含める。

`clock` は照会先で採取の完了時にシステム時計を一度読み、同じ時刻を `observed_at`、`clock.utc_time`、`clock.local_time` に使う。現地時刻、タイムゾーンの略称、UTC オフセットは採取プロセスで有効なタイムゾーンに従う。

Linux の `storage.mounts` は `/proc/self/mountinfo` のマウント ID、マウント先、マウントされたサブツリーのルート、マウント元、ファイルシステム種別、読み取り専用状態を返す。マウント ID は採取元の名前空間におけるスナップショット内の値。ネットワーク共有や仮想ファイルシステムも含む。マウントオプションの値や自動マウント先の容量は採取しない。 [Linux の mountinfo](https://man7.org/linux/man-pages/man5/proc_pid_mountinfo.5.html)

Linux の `storage.block_devices` は `/sys/class/block` のブロックデバイスを返し、サイズはバイトで示す。デバイス ID は Linux の major:minor で、マウントとデバイスの対応は `block_device_id` に、パーティションの親は `parent_id` に、device-mapper や RAID の下位デバイスは `backing_device_ids` に入れる。マウント側のデバイス番号が一致しない場合は、確認できるマウント元のブロックデバイスを使う。複数デバイスにまたがるファイルシステムの全構成や、未マウントのファイルシステム種別はここでは採取しない。Windows ではボリューム GUID と、そのボリュームに割り当てられたドライブ文字・マウント先の一覧を対応付ける。 [Linux の sysfs](https://www.kernel.org/doc/html/latest/filesystems/sysfs.html)

macOS ではマウント情報と `/usr/sbin/diskutil list -plist` の結果を照合し、ディスク、パーティション、APFS コンテナ、ボリュームとその関係を表す。[macOS の採取処理](internal/status/storage_darwin.go)

片方の一覧だけ取得できた場合は、取得できた一覧と `section_errors` を返す。ピア応答が既存の 1 MiB 上限を超える場合は `RESULT_TOO_LARGE` を返す。

### 短期履歴

目的は「現在の高負荷は一時的か、数分続いているか」を 1 台ごとに判断すること。`mesh_overview` で候補を見つけ、同じ `node_id` に `host_status` の `sections: ["history"]` を送る。[入力と結果の読み方](README.md#cpu-とメモリの短期履歴)を参照する。

| 設計上の選択 | 動作と理由 |
| --- | --- |
| 採取元で明示的に有効化 | `peer.json` のトップレベルで `"history": true`、単体なら `stdio -history`。既定では採取用 goroutine もバッファも作らない。監視クライアントから有効化できない |
| 対象ホストで 1 回ずつ採取 | 開始直後と以後約 10 秒ごとに CPU の累積値と物理メモリを読む。複数クライアントの照会頻度やメッシュの接続数で採取頻度は変わらない |
| 最長 300 秒、最大 30 点 | 時刻と件数の両方で古い行を除く。各行を古い順に返す。回答には `interval_seconds` と `window_seconds` が付く。空でも `samples` は配列 |
| RAM のみ | `state.json`、CA 台帳、台帳広告には含めない。ファイル保存、OS の過去ログの取り込み、アラート通知は行わない。プロセスや接続先を記録しない |
| 同じピアサービス内で保持 | `serveReady` の証明書再読み込みループの外で採取処理を 1 つ作る。リンク切断中も採取し、復帰後は窓内の行を取得できる。停止、バイナリ更新、管理セッションでの停止・再起動では失われる |
| 対象側だけが保持 | 中継と入口は要求時に結果を渡す。停止中の対象の過去データを入口だけで取得することはできない。履歴を無効にした中継も他者の照会を転送できる |

**計測の意味**

- Linux は [procfs の CPU 時間とメモリ](https://docs.kernel.org/filesystems/proc.html)、macOS は Mach の [CPU カウンター](https://github.com/apple-oss-distributions/xnu/blob/main/osfmk/mach/host_info.h) と [VM 統計](https://github.com/apple-oss-distributions/xnu/blob/main/osfmk/mach/vm_statistics.h)、Windows は [gopsutil のシステム CPU 時間取得](https://github.com/shirou/gopsutil/blob/v4.26.10/cpu/cpu_windows.go) と [GlobalMemoryStatusEx](https://learn.microsoft.com/en-us/windows/win32/api/sysinfoapi/nf-sysinfoapi-globalmemorystatusex) を利用する。OS がその実行ユーザーに提供する範囲を使う。
- `cpu.usage_percent` は 2 回の累積カウンターの差から計算する。稼働は user、nice、system、IRQ、soft IRQ、steal の合計、非稼働は idle と I/O wait の合計。Linux の guest を二重に加算しない。稼働の増分を両方の増分の和で割り 100 倍する。`cpu.sample_window_ms` は実際の経過時間。通常の `cpu` の約 1 秒平均と区間が異なる。
- `memory.total_bytes` と `memory.available_bytes` は各採取時点の値。各行の `observed_at` は対象の UTC 時刻で、結果全体の `observed_at` は照会の処理時刻。ホスト間の時刻ずれは補正しない。
- CPU の区間判定では [Go の単調時計と壁時計](https://pkg.go.dev/time#hdr-Monotonic_Clocks) を併用する。経過が 1 ミリ秒未満、壁時計が進まない、どちらかが 20 秒超、両者の差が 1 秒超の場合は CPU の区間平均を省く。壁時計が直前の行より過去になったら以前の系列を破棄する。スリープなどの空白を補間しない。

**欠測の読み方**

`enabled: false` は無効。`enabled: true` でも開始直後や全点の期限切れでは空配列になり得る。OS 読み取りはバッファのロック外で行い、照会時には既存の行だけをコピーする。CPU とメモリは別々に判定する。欠測した値のフィールドを省き、`samples[].missing` に理由を入れる。

| 理由 | 意味 |
| --- | --- |
| `warming_up` | CPU の前回値がない。初回またはカウンター読み取りの復旧直後 |
| `unavailable` | OS の制限、取得元がない、読み取りに失敗したなど。OS の生エラーは履歴に入れない |
| `gap` | 時計の変更、長い停止などで計測区間を連続として扱えない |
| `invalid_delta` | CPU の差分が負、合計が進まない、数値が不正など |

測定できた 0% は有効な値。履歴の読み出し自体は成功しても個別の値が欠けることがある。監視エージェントは `missing` を確認してから増減やピークを報告する。[実装](internal/status/history.go)・[検証方法](TESTING.md#短期履歴の検証)

## 認証と認可

### 監視用の入口

`serve` の `mcp_listen` は省略時に `127.0.0.1:8787`。空文字で無効になる。指定できるのはループバック IP とポートの組で、ピア間の待受 `peer.listen` とは独立している。`/mcp` では [Streamable HTTP ハンドラ](internal/mcpserver/http.go)がステートレスに JSON を返す。要求本文は最大 1 MiB。`Origin` があれば 1 値だけを受け付け、その値が `http://` と当該リクエストの `Host` の組に一致することを確認する。

**監視 HTTP はローカルの監視ポートに接続できるクライアントを信頼する。** 現行版にはユーザー別のログイン、OAuth、閲覧ノードや項目を利用者ごとに分ける ACL はない。ピア間 mTLS を有効にしても監視用 HTTP にクライアント証明書は要求しない。ローカル利用者同士を分離する必要があれば、OS アカウントや実行環境、接続経路を分ける。別端末からの利用は、その端末自身をピアにするか、アクセスを制御した SSH ポート転送を使う。

### ピアの通信方式

| 起動時の `peer` 設定 | 動作 |
| --- | --- |
| `ca_file`、`cert_file`、`key_file` がすべて未指定 | `plaintext`。暗号化とピア認証はない。ポートに到達できる端末を閉域網やファイアウォールで制限する |
| 3 ファイルすべてを指定 | `mtls`。起動時に鍵、証明書チェーン、ID、`clientAuth` と `serverAuth` の少なくとも一方があることを検証する。TLS 1.3 以上で相互認証する |
| 一部だけ指定、検証失敗、`peer.security` が実際のモードと矛盾 | 起動を中止する。平文へのフォールバックは行わない |

発信と待受は同じモードで動く。平文と mTLS は接続、台帳同期、中継ともに混在できない。Tailscale などで経路を保護しても平文ピアの ID と台帳は参加者の自己申告である。モードの変更はサービスの再起動時に行い、自分の ID を引き継いでほかのノードのレコードを破棄する。mTLS へ移る場合は事前に同じ ID の証明書を用意する。

- 発信には `clientAuth`、待受には `serverAuth` と接続時の DNS 名または IP に一致する SAN を用意する。両方を兼ねるノードには両方の用途を付ける。接続方向に合う用途と接続先の SAN はハンドシェイク時に検証する。例えば `client_only` の証明書で待受を設定すると、`config check` を通過しても着信を確立できない。自動更新元の `peer.renewal.url` を設定した場合は起動時にも `clientAuth` を要求する。
- 信頼する CA で相互にチェーンを検証し、`urn:hostmesh-mcp:node:<UUID>` 形式の URI SAN の ID、`Hello.node.id`、接続先として既知の ID を照合する。ID が曖昧な証明書は受け入れない。接続は双方の証明書チェーンで最も早い有効期限に達すると閉じる。
- 各ノードは自分のレコードをノード鍵で署名する。別のピアから転送されたレコードも受信側がチェーン、ID、署名を検証する。mTLS で再起動すると自ノードの更新番号を進め、新しい版に署名する。検証期限切れの他ノードは列挙対象から外す。`record_valid_until` は台帳レコードの検証期限である。
- `peer.deny_nodes` は管理者が各ピアに設定する ID の拒否リスト。接続、一覧、レコード取り込み、状態照会、更新経路に列挙された ID の判定に使う。設定ファイルの変更は次回起動から反映される。`peer.share_addresses: false` は台帳の IP と、ピアに返す `network` 内のアドレスを隠す。接続先として明示した `advertise` は別扱いになる。
- 通常の状態照会では中継ピアが要求と結果を読める。mTLS の保護単位は隣接ピア間のリンクである。中継には信頼できるホストを選ぶ。`serve` の状態照会ログには要求元、対象 ID、項目、経路、所要時間、結果コードを記録する。

[起動時の検証](cmd/hostmesh-mcp/serve.go)・[証明書と署名](internal/peer/tls.go)・[リンク上の照合](internal/peer/link.go)・[台帳](internal/state/store.go)

## CA の配置と信頼関係

**組み込みの CA を使う標準構成**では、発行用ホスト G を管理者が選び、通常のピアと発行サービスを別々に起動する。管理 MCP の `peer_start` と `ca_start` で試運転するときは、同じ管理プロセス内で独立したサービスとして実行できる。どちらの場合もピアの ID、鍵、設定、台帳と、発行局の鍵、設定、登録台帳は別に管理する。

```mermaid
flowchart TB
    root["オフラインのルート CA"] -->|"中間 CA 証明書を発行"| issuer
    subgraph G["管理者が選んだホスト G"]
        exitPeer["通常ピア serve"]
        exitPeer -->|"固定の TCP 転送先 127.0.0.1:9443"| issuer["発行サービス ca serve"]
        issuer --- registry["登録・失効台帳"]
        issuer --- key["中間 CA 鍵<br/>EST サーバー鍵"]
    end
    applicant["更新元 A"] <-->|"既存の mTLS Link"| relay["更新中継 B"]
    relay <-->|"既存の mTLS Link"| exitPeer
    admin["CA 管理者"] -->|"ローカルで登録・失効"| registry
```

図の G は構成例。全メッシュに共通の CA ホスト名や固定のリーダー ID はない。管理者が発行局の一意性とバックアップを管理する。**どのマシンが発行を担当するか**は配備した `ca serve -config …` または管理 MCP の `ca_start` の実行先を確認する。`admin_info.ca_config` は設定パスを返す。現在の管理セッションで起動したサービスの稼働確認には `service_status` を使う。通常の `host_list` に発行サービスは独立ノードとして載らない。`server_config.peer.renewal.gateway` はそのピアの転送先を示す。証明書の発行者名から物理ホストは確定できない。

### 初期化とファイルの所在

`hostmesh-mcp ca bootstrap -dir mesh-ca -server-name ca.example.internal` が新規作成する構成を示す。`mesh-ca` は指定例であり、絶対パスを固定していない。CA 設定内の相対パスは `ca.json` のあるディレクトリから解決する。初期化と発行は Go の X.509 実装で行う。[初期化処理](internal/authority/bootstrap.go)・[配置手順](CA.md#新しい-ca-を一括生成する)

| 保有場所とファイル | 用途 | 初期設定の有効期間 |
| --- | --- | --- |
| `mesh-ca/offline/root.pem`、`root.key` | 自己署名の信頼ルート。ルート秘密鍵をオフラインで管理 | 10 年 |
| `mesh-ca/online/issuer.pem`、`issuer.key` | オンライン中間 CA。ノード証明書に署名 | 1 年 |
| `mesh-ca/online/est-chain.pem`、`est.key` | 更新窓口を認証する専用サーバー証明書と専用鍵 | 180 日 |
| `mesh-ca/online/ca.json`、`root.pem`、`state/registry.json` | サービス設定、公開ルート、承認済みプロファイルと失効記録 | 設定と記録を継続使用 |
| 各ノードの `key_file`、`cert_file`、`ca_file` | 自分の秘密鍵、リーフから始まる公開チェーン、信頼する公開ルート | ノード証明書は既定 720 時間。発行チェーンの最短期限まで |

通常の証明書自動更新が対象にするのはノードのリーフ証明書。ルート、中間 CA、EST サーバー証明書の期限管理と交換は管理者が行う。CA ホスト G もピアとして参加する際には専用のノード鍵とノード証明書を用意する。署名鍵や EST サーバー鍵はノード鍵に流用しない。

### 初回登録と失効

1. 参加ノード上の `peer csr` が秘密鍵と署名済み PKCS#10 要求を生成する。CA に渡すのは CSR。鍵は参加ノードに残す。
2. CA 管理者が `ca inspect` で CSR の署名と既存登録を確認する。信頼できる経路で照合した CSR の SHA-256 と、承認する UUID、DNS 名、IP、必要なら `client_only` とシードを用意する。承認しない申請は登録しない。
3. `ca enroll` が承認済みプロファイルで発行し、公開鍵の指紋をキーとして台帳に登録する。初回登録と失効は CA ホスト上のローカル操作で完結し、更新窓口の起動を必要としない。
4. 参加者は公開チェーンと公開ルートを受け取り、手元の鍵と組み合わせる。シードは自ノードのリーフの非クリティカルな X.509 拡張に 1〜16 件格納できる。他ノードの証明書から初期接続先を採用しない。[OID と設定の優先順位](README.md#参加ノードの証明書にシードを含める)・[実装](internal/peer/certificate_seeds.go)
5. 漏洩時に `ca revoke` が登録鍵を失効させる。以後、その鍵での更新は拒否される。**既発行の証明書を使った接続には失効台帳が即時配信されない。** 期限前に遮断する際は関係ピアの `deny_nodes` も更新して再起動する。新しい鍵と CSR は管理者が作り直す。同じ ID を再利用しても以前の鍵の失効記録は保持される。[失効と再登録](CA.md#失効と再登録)

## 証明書の更新経路

更新するピアを A、中継を B、発行局に接続できる出口ピアを G とする。A が B に、B が G に到達できる状況で、G と同じホストに組み込みの発行サービスを置いた例を示す。各設定は `peer.renewal` の中に書く。

| 場所 | 設定例 | 役割 |
| --- | --- | --- |
| A | `{"url":"https://ca.example.internal:9443/.well-known/est/simplereenroll"}` | 自分の証明書を自動更新する。HTTPS のサーバー名検証と EST の要求先にこの URL を使う |
| B | `{"relay":true}` | 次のピアへの更新経路を知らせ、更新用のストリームを仲介する |
| G | `{"gateway":"127.0.0.1:9443"}` | 管理者が設定した固定 TCP 宛先に接続する。リモートから転送先を指定することはできない |

B や G 自身が更新する場合は同じ設定に `url` を追加する。G に `gateway` があれば、自分の更新時にもその宛先へ直接接続する。A に必要なのは認証したい発行サービスの名前と信頼ルートであり、A での CA ホスト名の DNS 解決や CA への直接接続は不要。G 側の `127.0.0.1` は G 自身を指す。通常照会の `peer.relay` と `trusted_relays` は更新の中継権限を設定しない。

### 経路の発見と障害

1. G は `[G]` を、B はその経路の先頭に自分を加えた `[B,G]` を隣接ピアに広告する。ここで各要素はノード ID。更新要求は選んだ経路に 1 回ずつ流す。全ピアへの一斉転送は行わない。
2. 経路の長さは出口を含む最大 8 ピア。広告元と先頭の不一致、重複 ID、不正な ID を検査する。自身または拒否 ID が入る経路は使わない。生きているリンクから得た最短の経路を選び、同じ長さなら先頭の ID が小さい方を優先する。
3. A が `open` に選んだ経路を付ける。各中継は権限と次のリンクの広告が一致することを確かめて転送する。ピアの離脱や経路変更後は到達性を再広告し、次回の試行で選び直す。転送中の更新要求の途中からは再開しない。
4. **出口の広告は CA の稼働を保証しない。** G から CA に接続できなければストリームを閉じる。A は更新失敗を検出して再試行する。出口側の TCP エラーの詳細までは A に伝わらない。G と CA のログも確認する。出口リンクが生きている限り、同じ経路を再度選ぶことがある。

**`deny_nodes` の適用範囲**

更新ストリームが運ぶ経路は次のピアから出口までの ID である。通常照会の `origin_id` は運ばない。A → B → G のとき、G に A の ID を拒否設定しても B から来た更新の依頼者が A かどうかを G は判別できない。A の再発行を止めるには CA で `ca revoke` を実行する。既存証明書によるピア接続も止める場合は、A が接続できる各相手で `deny_nodes` を適用する。

### 再発行と切り替え

```mermaid
sequenceDiagram
    participant A as 更新元 A
    participant B as 中継 B
    participant G as 出口 G
    participant CA as ca serve
    G-->>B: 更新経路 G
    B-->>A: 更新経路 B, G
    A->>B: open（B, G）
    B->>G: open（G）
    G->>CA: 設定済み宛先へ TCP 接続
    Note over A,CA: A と CA の間で追加の mTLS を確立
    A->>CA: 現在の鍵で署名した CSR を HTTPS で送信
    CA->>CA: 登録・失効・公開鍵・署名を検証
    CA-->>A: 再発行した証明書と中間証明書
    A->>A: 検証後に公開チェーンを置換し再接続
```

- **更新時期**　ノード証明書の `NotBefore` からチェーンの最短期限までを実効有効期間とし、約 3 分の 2 が過ぎると更新を試みる。1 回の期限は 30 秒。失敗時は待ち時間を段階的に延ばし、ばらつきを加え、残りの有効期間と `Retry-After` も考慮する。HTTP 202 などの保留では同じ CSR を再使用する。期限切れは手動の再登録が必要。
- **通信の保護**　A と CA が既存のピア間 mTLS の内側でさらに TLS 接続を確立する。中継は経路、通信量などを観測できるが、CSR と更新結果は内側の TLS で保護される。A は URL のホスト名を検証し、ピアの ID を持つサーバー証明書や HTTP リダイレクトを受け入れない。更新ストリームは 1 片最大 8,192 バイト、片方向 512 KiB、ピアごとに同時に保持するストリーム端は最大 16 個。中継では 1 件で両側の枠を使う。
- **発行条件**　A は既存鍵と現在の証明書の情報を使って CSR を作る。組み込みの CA は現在のクライアント証明書、CSR の署名と鍵の一致、失効、登録された ID を確認し、登録済みプロファイルの範囲で発行する。CSR に新しい名前を追加するだけで権限が増えることはない。
- **置換対象**　A は PKCS#7 の証明書のみの応答について、信頼チェーン、同一鍵と ID、既存の DNS・IP SAN と用途の維持、リーフと実効期限の延長を確認する。既存シードがあれば更新後にもシードを要求する。ローカルの証明書が更新開始時のものと一致することを確認し、公開チェーン `cert_file` だけを置換する。`ca_file` と `key_file` は別ファイルに保つ。
- **通信の再開**　同じプロセスで MCP とピア接続をいったん閉じ、証明書を読み直して同じポートで再開する。シードが証明書由来なら新しい証明書から読み直す。短期履歴を保持する。クライアントは切断を検出したら同じ URL に再接続する。設定や鍵の不一致などで再開できなければエラーで終了する。

[EST クライアント](internal/peer/renewal.go)・[更新ストリーム](internal/peer/renewal_stream.go)・[発行側](internal/authority/server.go)・[再開処理](cmd/hostmesh-mcp/serve.go)・[複数ピア経由の試験](TESTING.md#メッシュ経由の証明書更新)

## ローカル管理用 MCP

`mcp` は STDIO 上で管理ツールを登録し、`stdio` と HTTP の監視サーバーは従来の監視ツールを登録する。管理ツールはローカル OS アカウントの権限で動き、ピアのオーバーレイには転送しない。起動時にピア・CA・更新設定のパスを選び、管理操作は既存 CLI の発行局・台帳・設定検証・更新トランザクションを利用する。`admin call` は同じ MCP ハンドラと入力スキーマで単発 CLI 操作を提供する。設定更新は同じ設定パスを使う管理プロセス間で排他し、既存設定の SHA-256 を照合して置換する。セッション内で起動したサービスには個別のキャンセル・準備完了・終了通知があり、標準出力は管理プロトコル専用。明示的に指定した systemd ユニットはセッションの寿命に依存しない。[操作と対応 OS](ADMIN.md)

### 設定とプロセスの寿命

- `hostmesh-mcp config example` は JSON を標準出力に出す。`-join`、`-mtls`、`-history`、`-service` は併用できる。上書きしたくない既存ファイルに出力をリダイレクトしない。
- `serve -config peer.json` と `config check -config peer.json` は同じ構成検証を通す。1 MiB 以内の 1 個のオブジェクトを読み、未知の項目、不正な待受・シード、矛盾する証明書設定などを拒否する。検査だけでは台帳の取得、ポートの確保や他ホストへの接続を保証しない。起動後の `server_config` で実効設定を確認する。
- ピアの設定内で相対指定したパスはプロセスの作業ディレクトリが基準。`supervise` はピア設定の親ディレクトリで子を起動する。CA 設定内のパスは `ca.json` の親が基準。異なる起動方法を併用するときは絶対パスが分かりやすい。
- 管理 MCP の `admin_info` は管理対象のパスを示す。既存設定を変更するときは `config_read` → 編集 → `config_save`（`expected_sha256` を指定）→ `config_check` の順に実行する。競合時は現行の内容を読み直す。適用はサービスの再起動時。`service_status` はこの管理セッションから起動したサービスを確認する。管理者が指定した OS サービスを監視する `host_status` の `services` とは用途が異なる。
- 管理ツールを使えるクライアントには設定変更や CA の操作、許可したサービスの起動・停止を行う権限がある。管理アカウントと監視クライアントのアクセス範囲を分ける。ログは標準エラーに出す。シェルからの自動処理ではコマンドの終了コードと構造化された結果の両方を確認する。

## 配布と更新

### 作成と公開

製品のバージョンは [VERSION](cmd/hostmesh-mcp/VERSION) を基準に `0.0.0` から始める。コード変更と同じコミットでパッチ番号を上げ、マイナー・メジャーの変更は明示的な指示がある場合だけ行う。設計、テスト、コードは同じリポジトリで管理する。実行時の台帳、秘密鍵、テストで生成した証明書や一時出力は配布物に入れない。

[GitHub Actions](.github/workflows/ci.yml) で Linux の x86-64 と ARM64、Windows x64、macOS の Intel と Apple Silicon のテストを実行する。Windows は標準ユーザーでの試験も行う。配布対象は Linux の 2 種類の実行ファイルと Windows x64 の ZIP。macOS はソースから導入する。[OS 別の導入方法](INSTALL.md)を参照する。

通常のブランチ push で公開版は変わらない。`VERSION` と一致する `vX.Y.Z` タグで配布物を用意し、ドラフトに添付して公開し、GitHub の immutable release と各資産を検証してから Latest に指定する。Latest は公開版の選択を表す。`install.sh` にはその版の Linux バイナリのダイジェストを含める。[リリース手順](UPDATING.md#github-releases-で公開する)

### Linux ピアの自動更新

ピア証明書の自動更新とバイナリの更新は独立している。`source: "github"` の場合、更新処理は公式リポジトリの Latest と GitHub の署名済み証明を使う。リポジトリ ID、リリース ID、タグ、OS・アーキテクチャ別の資産名、SHA-256 を照合する。検証には GitHub の TUF 信頼ルートと Sigstore を利用する。別配布元には [Ed25519 署名付きマニフェスト](UPDATING.md#独自の署名付きマニフェストで配布する場合) も使える。

1. systemd で管理する `serve` は `update check` と `update apply`、小型機器などでは親プロセス `supervise` が更新を担当する。監督用バイナリは子と別のパスに置く。親はローカルの子をすぐに起動し、既定 24 時間ごと、または `SIGUSR1` で確認する。配布元に接続できなくても手元の版は起動できる。
2. 取得した候補を検証し、既存プロセス、バイナリ、設定、台帳が期待した組み合わせであることを確認する。更新処理は専用ロックで排他する。更新対象は子のバイナリ。親、CA サービス、他ピアへは配布しない。
3. 旧版を停止し、復旧用に旧バイナリと台帳を確保してから切り替える。固定の MCP URL、ピアポート、台帳、設定、鍵を再利用する。再起動中は一時的に切断される。新旧を同一 ID で同時起動しない。
4. 起動後に MCP 経由で期待する `node_id` とバージョンを照合する。監視 HTTP を無効にしたピアは別ピアの `observer_mcp_url` を使う。確認できたら更新を確定する。新しいプロセスの短期履歴は空から始まる。
5. 候補が起動・検証できなければ旧バイナリと台帳を復元して再起動する。処理中に電源が落ちた場合は未確定の記録を次の `supervise` 起動または `update apply` で検査する。更新用ファイルを手動で消さず、[更新手順と保存先の要件](UPDATING.md)を参照する。

## 障害時の挙動

| 観測結果 | 何が分かるか | 最初に確認すること |
| --- | --- | --- |
| `HOST_NOT_FOUND`、`AMBIGUOUS_HOST` | 入口で対象を確定できない | `host_list` の候補、同名ホストの IP、拒否設定、更新番号。確定した `node_id` を指定 |
| `unknown`、`disconnected`、`UNREACHABLE` | 台帳に名前があっても使える経路がない場合がある | `peer.advertise` への到達性、待受、SAN、通信モード、中継の許可を確認。直結や他の中継を使える相手への照会は続けられる |
| `BUSY`、`DEADLINE_EXCEEDED` | 同時処理の上限、または照会時間の超過 | 対象数、項目を絞る。間隔を空けて再試行する。`mesh_overview` の行別結果を確認 |
| `section_errors`、`COLLECTION_FAILED` | 一部または全項目を取得できなかった | 返ってきた値は利用可能。採取元のユーザー権限、OS API、対象パスを確認 |
| `history.enabled: false`、`missing`、`UNSUPPORTED_SECTION` | 設定が無効、値の欠測、経路上の機能未対応 | 採取元の設定、各行の理由、入口・中継・対象の版を順に確認 |
| 台帳をロックできない、証明書 ID が一致しない | 起動対象が既存の台帳を使えない | 先行プロセス、実際の `state_dir`、証明書の ID を確認。原因確認前に台帳を初期化しない |
| 更新経路なし、更新先との TLS 失敗、EST の拒否 | 証明書更新を完了できない | 出口への経路、発行サービス、URL の名前と証明書、時刻、登録、失効、発行チェーンの期限を確認 |
| CA の停止 | オンラインの再発行が滞る。既存リンクは証明書期限まで利用可能 | 同じ発行鍵・設定・登録台帳で復旧する。代替リーダーを自動選出する処理はない |
| 配布元の取得・検証に失敗 | バイナリ更新が保留される | 旧版で稼働を続け、通信、時刻、配布版と証明を確認する |

## 実装とテストの対応

| 責務 | 実装 | 主な確認方法 |
| --- | --- | --- |
| MCP 入力・対象解決 | [監視ツール](internal/mcpserver/server.go)・[名前解決](internal/service/service.go) | [単体 STDIO](cmd/hostmesh-mcp/main_test.go)・[リモート照会](cmd/hostmesh-mcp/serve_test.go) |
| 採取と短期履歴 | [採取](internal/status/native.go)・[履歴](internal/status/history.go) | [仮想時刻と欠測](internal/status/history_test.go)・[実プロセスと旧版](cmd/hostmesh-mcp/history_test.go) |
| 台帳・複数 NIC・発見 | [保存](internal/state/store.go)・[接続試行](internal/peer/discovery.go) | [IP の選択と永続化](internal/state/store_test.go)・[複数候補と分断復旧](internal/peer/discovery_test.go) |
| 通常中継・100 台の照会 | [中継](internal/peer/relay.go)・[一括照会](internal/mcpserver/overview.go) | [中継と拒否](internal/peer/relay_test.go)・[100 プロセス](cmd/hostmesh-mcp/overview_scale_linux_test.go) |
| CA と自動再発行 | [発行局](internal/authority)・[検証と置換](internal/peer/renewal.go) | [再発行検証](internal/peer/renewal_test.go)・[複数ホップと再起動](cmd/hostmesh-mcp/renewal_test.go) |
| 管理 CLI・管理 MCP | [管理操作](cmd/hostmesh-mcp/admin.go) | [管理セッション](cmd/hostmesh-mcp/admin_test.go)・[初回登録試験](TESTING.md#readme-から始める-mtls-初回登録相互照会試験0036) |
| 版の検証・切り替え | [GitHub の証明](internal/ghrelease)・[更新](cmd/hostmesh-mcp/update.go)・[監督](cmd/hostmesh-mcp/supervise_linux.go) | [通常更新](cmd/hostmesh-mcp/update_test.go)・[監督と復旧](cmd/hostmesh-mcp/supervise_linux_test.go) |

再現手順、OS ごとの制約、計測したメモリ使用量は [テスト設計](TESTING.md) に記載する。
