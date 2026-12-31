"""Build a checksum-pinned, private Network Requester transport in a fresh directory."""
from __future__ import annotations

import hashlib
import io
from pathlib import Path, PurePosixPath
import shutil
import tarfile
import urllib.request

ROOT = Path(__file__).resolve().parent
SOURCES = {
    "nym-socks5-client-core": ("socks", "4de27b2dc838ea2adfb419b051fec22beaa8d1071d9f3977f64c78305cc3809a"),
    "nym-socks5-proxy-helpers": ("helpers", "2e7cde17e5fe2cd376686f99a4d9c0a80c5de52e091ac6daee0bf136811e7151"),
    "nym-socks5-requests": ("requests", "f6e93ac59c20d1538db5134bd3af3da6979b2bdced029a6fe9d12631592e53c7"),
    "nym-ordered-buffer": ("order", "578c6ecb0fae2e76b6b4809a89517b21ee943c32c2391f650ec0adc71bb97112"),
    "nym-service-providers-common": ("services", "6d1054213c45fa52318ab51399cd4524ca9251c8e655f4ffdca72d0595996919"),
    "nym-sdk": ("sdk", "7f350cfa6c80d6cbd152b5100b04c3d409868669089ef18521c2c66738b01726"),
}
VERSION = "4.0.0"
MAX_SOURCE = 4 << 20


def download(name: str) -> bytes:
    if name not in SOURCES:
        raise ValueError("unapproved library")
    url = f"https://static.crates.io/crates/{name}/{name}-{VERSION}.crate"
    with urllib.request.urlopen(url, timeout=40) as response:
        if response.url != url or response.status != 200:
            raise ValueError("unexpected registry response")
        return response.read(MAX_SOURCE + 1)


def unpack(name: str, data: bytes, dest: Path):
    directory, expected = SOURCES[name]
    if len(data) > MAX_SOURCE or hashlib.sha256(data).hexdigest() != expected:
        raise ValueError(f"{name} checksum mismatch")
    output = dest / directory
    output.mkdir(mode=0o700)
    remaining = 20 << 20
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as archive:
        for member in archive:
            parts = PurePosixPath(member.name).parts
            if len(parts) < 2 or parts[0] != f"{name}-{VERSION}" or ".." in parts:
                raise ValueError("invalid crate path")
            if not member.isfile() or not 0 <= member.size <= remaining:
                raise ValueError("invalid crate member")
            remaining -= member.size
            path = output.joinpath(*parts[1:])
            path.parent.mkdir(parents=True, exist_ok=True)
            with archive.extractfile(member) as source, path.open("xb") as target:
                shutil.copyfileobj(source, target)


def edit(path: Path, before: str, after: str):
    data = path.read_text()
    if data.count(before) != 1:
        raise ValueError("SDK layout changed")
    path.write_text(data.replace(before, after))


def no_storage(dest: Path):
    # The upstream desktop defaults request persistent credential, reply and
    # gateway stores. This process has a single, in-memory session.
    for crate, order in (
        ("socks", ("credentials", "surb", "gateways")),
        ("services", ("surb", "gateways", "credentials")),
    ):
        manifest = dest / crate / "Cargo.toml"
        features = "".join(f'    "fs-{item}-storage",\n' for item in order)
        edit(manifest, "features = [\n" + features + "]", "features = []")
        spec = '[dependencies.nym-credential-storage]\nversion = "4.0.0"'
        edit(manifest, spec, spec + "\ndefault-features = false")
    edit(dest / "services/src/lib.rs", '#[cfg(not(target_arch = "wasm32"))]\npub mod storage;', "")


def private_transport(dest: Path):
    # The SDK normally accepts TCP on a SOCKS port. Replace this end with
    # anonymous socket pairs. There is no second listener, path or password.
    # These are the only remaining uses of tap in the local client. Rust's
    # Result::inspect_err has the same behavior and needs no extra crate.
    for crate in ("socks", "requests"):
        edit(dest / crate / "Cargo.toml", '[dependencies.tap]\nversion = "1.0.1"\n\n', "")
    for source in ("request.rs", "response.rs"):
        module = dest / "requests/src" / source
        edit(module, "use tap::TapFallible;\n", "")
        edit(module, ".tap_err(|err| {", ".inspect_err(|err| {")
    server = dest / "socks/src/socks/server.rs"
    edit(server, "use tap::TapFallible;\nuse tokio::net::TcpListener;", """// Vetra. One producer per short-lived child process.
use tokio::net::UnixStream;
use tokio::sync::{mpsc, Notify};
static PAIRS: std::sync::OnceLock<mpsc::Sender<UnixStream>> = std::sync::OnceLock::new();
static READY: Notify = Notify::const_new();

pub async fn wait_ready() {
    // Notify retains a permit even if serve reaches readiness first.
    READY.notified().await;
}

pub fn session_pair() -> std::io::Result<UnixStream> {
    let tx = PAIRS.get().ok_or(std::io::ErrorKind::NotConnected)?;
    let (client, server) = UnixStream::pair()?;
    tx.try_send(server).map_err(|_| std::io::ErrorKind::WouldBlock)?;
    Ok(client)
}""")
    edit(server, "    listening_address: SocketAddr,\n", "")
    edit(server, "        bind_address: SocketAddr,", "        _bind_address: SocketAddr,")
    edit(server, '        info!("Listening on {bind_address}");\n', "")
    edit(server, "            listening_address: bind_address,\n", "")
    # The entire permitted browser burst can arrive before the first
    # incoming.recv() is polled. Keep this bound aligned with MAX_STREAMS.
    edit(server, """let listener = TcpListener::bind(self.listening_address)
            .await
            .tap_err(|err| log::error!("Failed to bind to address: {err}"))?;""",
         """let (tx, mut incoming) = mpsc::channel::<UnixStream>(24);
        if PAIRS.set(tx).is_err() {
            return Ok(());
        }""")
    edit(server, "Ok((stream, remote)) = listener.accept() => {", "Some(stream) = incoming.recv() => {")
    edit(server, '&format!("Socks5Client::{remote}")', '"Socks5Client::private"')

    client = dest / "socks/src/socks/client.rs"
    edit(client, "use std::net::SocketAddr;\n", "")
    edit(client, "use tokio::net::TcpStream;", "use tokio::net::UnixStream as TcpStream;")
    # An unnamed peer has no IP address. Drop the SDK's IP-based debug labels.
    edit(client, '''    /// Returns the remote address that this stream is connected to.
    fn peer_addr(&self) -> io::Result<SocketAddr> {
        match self {
            StreamState::RunningProxy => Err(io::Error::new(
                io::ErrorKind::NotFound,
                "stream is being used to run the proxy",
            )),
            StreamState::Available(ref stream) => stream.peer_addr(),
        }
    }

''', "")
    for message in ("New connection from: {}", "Authenticating w/ {}"):
        edit(client, '''        debug!(
            "''' + message + '''",
            self.stream
                .peer_addr()
                .map_err(|source| SocksProxyError::PeerAddrExtractionFailure { source })?
                .ip()
        );
''', "")
    edit(client, '''let peer_addr = match stream.peer_addr() {
            Ok(peer_addr) => peer_addr,
            Err(err) => {
                log::error!("Unable to extract the remote peer address: {err}");
                return;
            }
        };
        let local_stream_remote = peer_addr.to_string();''',
         'let local_stream_remote = String::from("private pair");')
    helpers = dest / "helpers/src/proxy_runner"
    edit(helpers / "mod.rs", "net::TcpStream, sync::Notify", "net::UnixStream as TcpStream, sync::Notify")
    for half in ("inbound", "outbound"):
        edit(helpers / (half + ".rs"), "net::tcp::Owned", "net::unix::Owned")
    for source in (dest / "socks/src").rglob("*.rs"):
        if any(token in source.read_text() for token in ("TcpListener", "UnixListener", ".accept()", "::bind(")):
            raise ValueError("unexpected listener in requester library")


def cancel_safe(dest: Path):
    # Closing the parent's pipe can coincide with an in-flight SOCKS setup.
    # Upstream treats a closed channel or vanished socket as a panic. This
    # library runs with panic=abort, so turn only these races into normal EOF.
    client = dest / "socks/src/socks/client.rs"
    for method in ("send_anonymous_connect_to_mixnet",
                   "send_connect_to_mixnet_with_return_address", "send_connect_to_mixnet"):
        sig = f"async fn {method}(&mut self, remote_address: RemoteAddress)"
        edit(client, sig + " {", sig + " -> bool {")
    for next_method in ("send_connect_to_mixnet_with_return_address", "send_connect_to_mixnet"):
        suffix = "\n    }\n\n    async fn " + next_method + "("
        edit(client, '.expect("InputMessageReceiver has stopped receiving!");' + suffix,
             ".is_ok()" + suffix)
    edit(client, """        self.send_connect_to_mixnet(remote_proxy_target.clone())
            .await;""", """        if !self.send_connect_to_mixnet(remote_proxy_target.clone()).await {
            return;
        }""")
    for version in (4, 5):
        func = f"acknowledge_socks{version}"
        edit(client, f"self.{func}().await,", f"self.{func}().await?,")
        edit(client, f"async fn {func}(&mut self) {{",
             f"async fn {func}(&mut self) -> Result<(), SocksProxyError> {{")
    for marker in ("Writes a Socks4 header", "Authenticate the incoming request"):
        suffix = "\n    }\n\n    /// " + marker
        edit(client, ".unwrap();" + suffix,
             ".map_err(|source| SocksProxyError::SocketWriteError { source })" + suffix)
    # The receive buffer can disappear when registration is cancelled.
    listener = dest / "socks/src/socks/mixnet_responses.rs"
    edit(listener, "    ) -> Self {\n        let (mix_response_sender,",
         "    ) -> Option<Self> {\n        let (mix_response_sender,")
    edit(listener, ".unwrap();\n\n        MixnetResponseListener {",
         ".ok()?;\n\n        Some(MixnetResponseListener {")
    edit(listener, "            shutdown,\n        }\n    }\n\n    fn on_control_response",
         "            shutdown,\n        })\n    }\n\n    fn on_control_response")
    server = dest / "socks/src/socks/server.rs"
    edit(server, "let mut mixnet_response_listener = MixnetResponseListener::new(",
         "let Some(mut mixnet_response_listener) = MixnetResponseListener::new(")
    edit(server, "        );\n        self.shutdown.try_spawn_named(",
         "        ) else { return Ok(()); };\n        self.shutdown.try_spawn_named(")
    edit(server, "        let shutdown = self.shutdown.clone_shutdown_token();\n        loop {",
         "        let shutdown = self.shutdown.clone_shutdown_token();\n        READY.notify_one();\n        loop {")


def prepare(dest: Path, fetch=download):
    dest.mkdir(mode=0o700)
    (dest / "src").mkdir(mode=0o700)
    for name in ("Cargo.toml", "Cargo.lock", "src/lib.rs", "src/requester.rs"):
        shutil.copyfile(ROOT / name, dest / name)
    for name in SOURCES:
        unpack(name, fetch(name), dest)
    no_storage(dest)
    private_transport(dest)
    cancel_safe(dest)
    discovery = dest / "sdk/src/mixnet/socks5_discovery.rs"
    # The requested destination is resolved by the exit. Use system DNS for
    # the Nym directory rather than adding a public DNS provider on the Mac.
    edit(discovery, "let nym_api_urls = NymNetworkDetails::new_mainnet().nym_api_urls();",
         """nym_http_api_client::HickoryDnsResolver::new().use_system_resolver();
    let nym_api_urls = NymNetworkDetails::new_mainnet().nym_api_urls();""")
    marker = "let Some(nr_info) = node.description.network_requester.clone() else {"
    edit(discovery, marker,
         "if node_meta.performance.round_to_integer() < 90 { continue; }\n        " + marker)
