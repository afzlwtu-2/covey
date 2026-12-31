# Writing a Covey plugin

A plugin is one program that anyone can write, in any language, and offer from any web server. Covey downloads it, checks who signed it and runs it. It can add **commands**, a **page**, something that runs in the **background**, or a **link**: a new way for devices to reach each other.

Two complete samples with nothing but Go's standard library: [`examples/plugins/hello`](../examples/plugins/hello/main.go) (command, page, settings) and [`examples/plugins/tcplink`](../examples/plugins/tcplink/main.go) (a link). `examples/plugins/build.sh KEYFILE FOLDER` builds both into a repository.

**A plugin runs with Covey's own rights**: it can read the owner's files and use the network. Covey does not contain it. It says so when a repository is added. Add only repositories you trust.

## The program

One ELF executable per kind of device (`linux-x86_64`, `linux-aarch64`, `android-aarch64`, `android-x86_64`), statically linked or using only what is on every such device. Covey starts it like this:

| Started as | When | What it does |
| --- | --- | --- |
| `PLUGIN --version` | once, before it is installed | exits with 0: the program works on this device |
| `PLUGIN serve` | for a page or link, or while a background plugin is installed | serves the socket (below) until its standard input ends |
| `PLUGIN config get` | settings are read (a preset) | prints them as one JSON value; exits with an error when it has none |
| `PLUGIN config set` | settings are given | reads JSON from standard input and saves it, or prints what is wrong and exits with an error. A running plugin is restarted after that |
| `PLUGIN ARGS…` | `covey run PLUGIN ARGS…` | whatever its commands are |

Environment:

| Variable | |
| --- | --- |
| `COVEY_PLUGIN_API` | version of this contract, now `1` |
| `COVEY_PLUGIN_ID` | the plugin's id |
| `COVEY_PLUGIN_DATA` | its own private folder. It stays when the plugin is removed, unless the owner also deletes the data |
| `COVEY_CORE`, `COVEY_STATE` | run `$COVEY_CORE --state $COVEY_STATE COMMAND…` to use Covey itself (`peers`, `send-text`, …) |
| `COVEY_LINK_INCOMING` | for links, see below |

`serve` finds a listening Unix socket as **file descriptor 3** and accepts connections on it. Its standard input carries JSON lines from Covey, which it may ignore except for one thing: **when standard input ends, exit**. A page-only plugin gets `{"idle":true}` after five quiet minutes: exit, or answer `{"stay":true}` on standard output to go on. `{"busy":true}` / `{"busy":false}` on standard output keeps the device awake and lets it sleep again. Everything on standard error goes to Covey's log: no secrets there.

A program that stops by itself is started again, after a pause that grows.

## A page

Answer HTTP on the socket. `covey open PLUGIN` and the store's **Open** show it in this device's browser on a loopback address that only a browser opened from Covey can use; the plugin needs no sign-in of its own.

## A link

A link carries connections between two paired devices. It does **not** have to encrypt or know who is there: Covey runs its own mutually authenticated TLS inside and checks the device's identity itself. Direct LAN is the only link built into Covey; Tailscale, WireGuard and the relay use this same contract.

**Covey asks** on the plugin's socket: one JSON line, answered by one JSON line, one request per connection.

```json
{"covey_link":1,"op":"dial","peer":"DEVICE_ID","endpoint":"ADDRESS","network":"","options":{}}
```

| `op` | Answer (always with `"covey_link":1`) |
| --- | --- |
| `status` | `state`: `running`, `starting`, `login` (with `login_url`) or `off`; `detail` for the owner; `endpoints`: the addresses other devices reach this one at, in the link's own form (up to 255 characters) |
| `probe` | whether `endpoint` answers: `path` (such as `direct`), `rtt_ms`, `relay`, `direct`; `endpoint` when another one is used |
| `online` | `online`: the device can be reached without waking it |
| `dial` | an empty answer, and from then on the connection **is** the stream to `endpoint` |

`"error":"TEXT"` refuses any of them. `network`, when set, is the only network (an Android handle) the stream may use; a link that cannot keep to it answers `"network_changed":true`. Connections that do not start with `{` are HTTP for the plugin's page.

**The link hands over** each connection from another device: it connects to the Unix socket in `COVEY_LINK_INCOMING`, writes one line and then the raw stream.

```json
{"covey_link":1,"link":"PLUGIN_ID","from":"IP:PORT"}
```

Pass the end of each direction on by itself (half-close): downloads and terminals rely on it.

Devices tell each other their addresses in every link both have, over any connection they already have. After that the link is one of the ways to that device, and `--transport PLUGIN_ID` chooses it.

## A repository

```json
{
  "name": "My plugins",
  "about": "What they are for",
  "plugins": [
    {"id": "hello", "version": "1.0.0", "name": "Hello", "about": "One line for the store",
     "website": "https://example.com", "min_core": "0.4.0",
     "command": true, "page": true, "background": false, "link": false,
     "files": {"linux-x86_64": "bin/hello-amd64", "android-aarch64": "bin/hello-arm64"}}
  ]
}
```

```sh
go run ./cmd/covey-pack key my.key                       # once; keep the file, and keep it private
go run ./cmd/covey-pack repo repo.json my.key public/    # signs everything into public/
```

Put `public/` on any web server. Owners add its address in **Settings → Add-ons → Repositories** or with `covey repo add https://example.com/public`. The id has 2 to 31 small letters, digits and `_`, starts with a letter and is not one Covey uses itself.

Covey remembers the repository's key when it is added and accepts nothing signed with another one, so a lost key means a new repository. Plain `http` works for this computer and private networks; on the internet it needs the key in the address (`http://HOST/PATH#KEY`). Plugins are updated when the owner says so, never by themselves: the store lists them first under **Updates**, and Settings → Add-ons says how many there are (Covey asks the repositories when the owner opens the store or Settings, at most every 12 hours for the latter). An update replaces only the plugin's program; Covey keeps running, and a plugin that is working (`stay`) is replaced once it is done.

## Its data

Everything a plugin keeps belongs in `COVEY_PLUGIN_DATA`: Covey can then move it without knowing what it is. The plugin's page in the store has **Export data** and **Import data**, and Remove can delete it too. In a terminal:

```sh
covey plugin-data export hello ~/Documents   # hello-DATE-TIME.coveydata, readable only by you
covey plugin-data import hello FILE          # replaces what is there
covey plugin-data delete hello
```

Covey stops the plugin meanwhile and starts it again. An import is unpacked and checked before anything is replaced. It is refused when the file is damaged, belongs to another plugin (also one with the same id and another key), or comes from a newer version than the installed one, so a plugin must read the data of its own earlier versions. Links and sockets in the folder are left out. The file is not encrypted.

## Presets

`covey preset make` prints what this device has as JSON: repositories, add-ons and plugins with their settings (from `config get`). `covey preset apply -` makes a device like that, and **Set up over SSH** sends one, with all packages, to a new computer:

```json
{"covey_preset": 1,
 "repos": [{"url": "https://example.com/public", "key": "64 hex digits", "name": "My plugins"}],
 "addons": ["files.host", "terminal", "relay"],
 "plugins": [{"id": "hello", "key": "64 hex digits", "settings": {"greeting": "Hi"}}],
 "run": [{"args": ["export", "media", "/srv/media"]}]}
```

`run` holds Covey commands for everything else, each with optional `input`. A preset can hold secrets: it is only passed on standard input and saved in files nobody else can read.
