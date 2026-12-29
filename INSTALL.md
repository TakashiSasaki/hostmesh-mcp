# インストール

コマンド名は Linux・macOS では `hostmesh-mcp`、Windows では `hostmesh-mcp.exe` です。[最新の配布版](https://github.com/TakashiSasaki/hostmesh-mcp/releases/latest)・[リリース一覧](https://github.com/TakashiSasaki/hostmesh-mcp/releases)

| 使う環境 | 導入方法 |
| --- | --- |
| Linux（ARM64、x86-64） | [配布版を 1 行で導入](#linux-の配布版) |
| macOS（Apple Silicon、Intel） | [Mac のターミナルでビルド](#linux-と-macos) |
| Windows x64 | [Windows ホストにネイティブ版を導入](#windows) |

## 既存環境からの更新

0.0.38 から Linux の監視用 `stdio` も既定で読み取り専用です。これまで `process_kill` を使っていた場合は、必要なクライアントだけ引数を `["stdio", "-allow-process-kill"]` に変更してください。管理用の `mcp` と `admin` の権限は変わりません。

0.0.36 以降、`state.json`（ノード ID と台帳）と `state.lock`（排他ロック）の既定の保存先は次のとおりです。

| OS | 既定の状態ディレクトリ |
| --- | --- |
| Linux | `$XDG_CONFIG_HOME/hostmesh-mcp/state`（未設定時は `~/.config/hostmesh-mcp/state`） |
| macOS | `~/Library/Application Support/hostmesh-mcp/state` |
| Windows | `%AppData%\hostmesh-mcp\state` |

旧版から更新する場合は、監視 MCP の `server_config` が返す `state_dir` で使用中の保存先を確認してください。旧名の既定ディレクトリだけに台帳またはロックが残っている場合、新版は起動を止め、移行元と移行先を表示します。既存のノード ID と台帳は次の手順で引き継げます。

1. 台帳を使うプロセスを停止します。`supervise` やサービスマネージャーを使っている場合は、自動再起動も止めます。
2. 移行先が空であることを確認し、使用中の `state` ディレクトリの中身を上表の場所に移します。移行先に既存の台帳があれば、上書きせず、どちらのノードを起動するか確認してください。
3. 新版を起動し、`server_config` の `state_dir` と `node_id` を確認します。`stdio -state-dir` やピア設定の `state_dir` を明示している場合は、その指定が優先されます。

[短期履歴](README.md#cpu-とメモリの短期履歴)は v0.0.44 以降で有効にできます。旧版と設定を共用する間は `history` 項目自体を省いてください。旧版は `false` を指定しても未知の設定として起動を拒否します。

mTLS メッシュは既存証明書のままピアを先に更新し、最後に発行局を更新してください。0.0.35 の発行局は新規登録・更新とも `urn:hostmesh-mcp:node:<UUID>` を発行します。0.0.34 以前のピアはこの識別子を認識できません。配備済みサービスや MCP クライアントで実行ファイルを指定している場合は、その起動パスも確認してください。

## Linux の配布版

`curl`、`sh`、`sha256sum`、`mktemp` が使える環境で、インストールするユーザーとして実行します。

```sh
curl -fsSL https://github.com/TakashiSasaki/hostmesh-mcp/releases/latest/download/install.sh | sh
```

インストーラーは CPU を判別し、同じリリースのバイナリを取得して SHA-256 と版を検査します。成功すると `~/.local/bin/hostmesh-mcp` に配置し、版と絶対パスを表示します。既存の通常ファイルは検査後に置き換えます。導入先を変えるには `sh` の前に `HOSTMESH_INSTALL_DIR=/絶対パス` を指定します。常駐ピアの切り替えには[更新ガイド](UPDATING.md)を使ってください。

手動で導入する場合は、リリースページで `hostmesh-mcp-<版>-linux-amd64`（x86-64）または `hostmesh-mcp-<版>-linux-arm64`（ARM64）と `SHA256SUMS` を同じ空のディレクトリに保存します。`asset` をダウンロードしたファイル名に合わせてください。

```sh
asset=hostmesh-mcp-0.0.43-linux-arm64
awk -v file="$asset" '$2 == file' SHA256SUMS | sha256sum -c - &&
  mkdir -p "$HOME/.local/bin" &&
  cp "$asset" "$HOME/.local/bin/hostmesh-mcp" &&
  chmod 755 "$HOME/.local/bin/hostmesh-mcp"
```

GitHub のリリース証明も検証する場合は、`gh release verify-asset` 対応の GitHub CLI で、ファイル名を変更する前に次のように実行します。タグとファイル名は取得した版に合わせます。

```sh
gh release verify-asset v0.0.43 hostmesh-mcp-0.0.43-linux-arm64 -R TakashiSasaki/hostmesh-mcp
```

導入後は[起動と MCP クライアントの設定](#起動と-mcp-クライアントの設定)へ進んでください。

## Linux と macOS

Git と Go を用意します。この版が指定する Go ツールチェーンは 1.27.3 です。Go のインストーラーは、Linux では ARM64 または AMD64、macOS では Apple Silicon 用の ARM64 または Intel 用の AMD64 を選びます。[Go の導入手順](https://go.dev/doc/install)

ターミナルで、次のコマンドを実行します。main ブランチを取得し、実行ファイルを自分のホームディレクトリに配置します。

```sh
git clone https://github.com/TakashiSasaki/hostmesh-mcp.git
cd hostmesh-mcp
mkdir -p "$HOME/.local/bin"
CGO_ENABLED=0 go build -trimpath -o "$HOME/.local/bin/hostmesh-mcp" ./cmd/hostmesh-mcp
"$HOME/.local/bin/hostmesh-mcp" version
```

### 起動と MCP クライアントの設定

インストールした版と実行ファイルの絶対パスを確認します。MCP クライアントにはこの絶対パスを登録し、引数に `stdio` を1つ指定します。接続後に `server_version` を呼び出し、同じ版が返ることを確認してください。

```sh
"$HOME/.local/bin/hostmesh-mcp" version
printf '%s\n' "$HOME/.local/bin/hostmesh-mcp"
```

メッシュのピアとして起動する場合は、同じ台帳を使う `stdio` を停止してから、設定ファイルを新規作成するディレクトリで次を実行します。ひな型はローカルで試すためのループバック設定です。別ホストから参加する場合は待受・広告アドレスと接続元の制限を先に確認してください。[2 台を接続する手順](README.md#2-台を接続する)

```sh
"$HOME/.local/bin/hostmesh-mcp" config example > peer.json
"$HOME/.local/bin/hostmesh-mcp" config check -config peer.json
"$HOME/.local/bin/hostmesh-mcp" serve -config peer.json
```

既定の MCP 接続先は `http://127.0.0.1:8787/mcp` です。macOS ではプロセス一覧と個別照会を利用でき、プロセス終了ツールは対象外です。Linux での常駐・バイナリ自動更新の設定は[更新ガイド](UPDATING.md)にあります。

### 小型 Linux 機器への転送

対象機器に Go を入れる余裕がない場合は、上で取得したソースディレクトリでクロスビルドし、生成した実行ファイルを機器にコピーできます。以下は **64 ビット ARM の Linux** 向けです。コピー先で実行権限を付け、`./hostmesh-mcp version` で確認します。

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 GOARM64=v8.0 go build -trimpath -o hostmesh-mcp ./cmd/hostmesh-mcp
```

32 ビット ARM は CI の検証対象外です。32 ビット OS を搭載した機器では、CPU と OS に合う `GOARCH=arm`・`GOARM` を選び、対象機器上で動作を確認してください。

## Windows

監視したい Windows x64 マシン上で `hostmesh-mcp.exe` を実行します。Windows の OS・カーネル、CPU、物理メモリ、ページファイル、プロセス、ネットワークインターフェース、ドライブ文字・ボリュームを一般ユーザーの権限で照会できます。

### テスト済みの exe を使う

1. [最新リリース](https://github.com/TakashiSasaki/hostmesh-mcp/releases/latest) の **Assets** から `hostmesh-mcp-<版>-windows-amd64.zip` と `SHA256SUMS` をダウンロードします。
2. PowerShell で次を実行します。`$version` を取得した版に合わせてください。ZIP の SHA-256 が一致すると、実行ファイルをユーザーの `AppData\Local\Programs\hostmesh-mcp` に展開します。

   ```powershell
   $version = '0.0.43'
   $name = "hostmesh-mcp-$version-windows-amd64.zip"
   $zip = Join-Path "$HOME\Downloads" $name
   $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $zip -ErrorAction Stop).Hash
   if ((Get-Content "$HOME\Downloads\SHA256SUMS" -ErrorAction Stop) -notcontains "$hash  $name") {
       throw 'SHA-256 mismatch'
   }
   $installDir = Join-Path $env:LOCALAPPDATA 'Programs\hostmesh-mcp'
   Expand-Archive -LiteralPath $zip -DestinationPath $installDir -Force -ErrorAction Stop
   $exe = Join-Path $installDir 'hostmesh-mcp.exe'
   & $exe version
   $exe
   ```

3. Windows の MCP クライアントに、最後に表示された **exe の絶対パス**をコマンド、`["stdio"]` を引数として登録します。接続後、`host_status` に次の引数を渡し、`node.os` が `windows` であること、`storage.mounts` にシステムドライブがあることを確認します。

   ```json
   {"sections":["system","memory","swap","processes","storage"]}
   ```

ピアとして HTTP で起動する場合は、新しい設定ファイルの保存先で次を実行します。PowerShell の世代による既定の文字コードの違いを避けるため JSON を UTF-8 で保存します。別マシンからメッシュに参加する方法は[ピア接続の手順](README.md#2-台を接続する)を参照してください。

```powershell
[IO.File]::WriteAllText((Join-Path $PWD 'peer.json'), ((& $exe config example) -join [Environment]::NewLine))
& $exe config check -config peer.json
& $exe serve -config peer.json
```

### PowerShell でソースからビルドする

ソースからビルドする場合は、Windows 用の Git と Go を導入し、次のコマンドで同じ場所にネイティブ版をインストールできます。[Go の導入手順](https://go.dev/doc/install)

```powershell
git clone https://github.com/TakashiSasaki/hostmesh-mcp.git
cd hostmesh-mcp
$installDir = Join-Path $env:LOCALAPPDATA 'Programs\hostmesh-mcp'
New-Item -ItemType Directory -Force $installDir | Out-Null
$exe = Join-Path $installDir 'hostmesh-mcp.exe'
$env:CGO_ENABLED = '0'
go build -trimpath -o $exe ./cmd/hostmesh-mcp
& $exe version
```
