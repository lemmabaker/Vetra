//! Background relay for two public Kick hosts on HTTPS.
//! No root, system proxy, credentials, application TLS termination, or persisted identity.
mod requester;

use requester::Tunnel;
use rustls::server::Acceptor;
use std::{io::Cursor, os::unix::fs::PermissionsExt, sync::Arc, time::Duration};
use tokio::{
    io::{copy_bidirectional, AsyncReadExt, AsyncWriteExt},
    net::{UnixListener, UnixStream},
    sync::{Notify, Semaphore},
    time::timeout,
};
type Result<T> = std::result::Result<T, &'static str>;
const MAX_STREAMS: usize = 24;
const MAX_TLS: usize = 65536;
const API: &str = "web.kick.com";
const SITE: &str = "kick.com";
// The local socket is only for the panel that launched this child. Even
// another process owned by the same user must not submit an internal stream.
#[derive(Clone, Copy)]
struct Panel {
    pid: i32,
    uid: u32,
}

impl Panel {
    fn accepts(self, socket: &UnixStream) -> bool {
        socket.peer_cred().is_ok_and(|peer| {
            self.pid > 1 && peer.pid() == Some(self.pid) && peer.uid() == self.uid
        })
    }
}

fn listener() -> Result<UnixListener> {
    let path = "relay.sock";
    let socket = UnixListener::bind(path).map_err(|_| "bind")?;
    std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o600))
        .map_err(|_| "permission")?;
    Ok(socket)
}

// Parse only enough of the original ClientHello to verify its destination.
// The unmodified records go to Kick. The browser verifies the server certificate.
async fn check_sni(c: &mut (impl tokio::io::AsyncRead + Unpin)) -> Result<(&'static str, Vec<u8>)> {
    let mut ac = Acceptor::default();
    let mut buf = Vec::new();
    for _ in 0..10 {
        let mut header = [0u8; 5];
        c.read_exact(&mut header).await.map_err(|_| "closed")?;
        let n = u16::from_be_bytes([header[3], header[4]]) as usize;
        if header[0] != 22 || header[1] != 3 || n == 0 || n > 16384 || buf.len() + 5 + n > MAX_TLS {
            return Err("tls-record");
        }
        let p = buf.len();
        buf.extend_from_slice(&header);
        buf.resize(p + 5 + n, 0);
        c.read_exact(&mut buf[p + 5..])
            .await
            .map_err(|_| "closed")?;
        let mut rd = Cursor::new(&buf[p..]);
        while (rd.position() as usize) < n + 5 {
            if ac.read_tls(&mut rd).map_err(|_| "tls")? == 0 {
                return Err("tls");
            }
            if let Some(ok) = ac.accept().map_err(|_| "hello")? {
                let host = match ok.client_hello().server_name() {
                    Some(SITE) => SITE,
                    Some(API) => API,
                    _ => return Err("other-sni"),
                };
                if rd.position() as usize != n + 5 {
                    return Err("extra");
                }
                return Ok((host, buf));
            }
        }
    }
    Err("too-many")
}
// Check the public certificate on a separate socket. We never issue an HTTP
// request here, pass browser bytes into the checker, or use a local CA.
async fn verify_route(
    net: &Tunnel,
    host: &'static str,
    connector: tokio_rustls::TlsConnector,
) -> Result<()> {
    let remote = net.dial(host).await?;
    let name = rustls::pki_types::ServerName::try_from(host).map_err(|_| "name")?;
    let mut verified = connector
        .connect(name, remote)
        .await
        .map_err(|_| "certificate")?;
    let _ = timeout(Duration::from_millis(300), verified.shutdown()).await;
    Ok(())
}

async fn preflight(net: &Tunnel) -> Result<()> {
    let roots = rustls::RootCertStore::from_iter(webpki_roots::TLS_SERVER_ROOTS.iter().cloned());
    let config = rustls::ClientConfig::builder()
        .with_root_certificates(roots)
        .with_no_client_auth();
    let connector = tokio_rustls::TlsConnector::from(Arc::new(config));
    tokio::try_join!(
        verify_route(net, API, connector.clone()),
        verify_route(net, SITE, connector)
    )?;
    Ok(())
}

// The first real request can be to either the site or the API. Do not send
// an extra speculative connection to the site for an API-only workload.
#[derive(Default)]
struct FirstResponse {
    requested: Notify,
    answered: Notify,
}

impl FirstResponse {
    async fn stalled(&self, limit: Duration) {
        self.requested.notified().await;
        if timeout(limit, self.answered.notified()).await.is_ok() {
            std::future::pending::<()>().await;
        }
    }
}

async fn forward_start(
    remote: &mut (impl tokio::io::AsyncRead + Unpin),
    local: &mut (impl tokio::io::AsyncWrite + Unpin),
    limit: Duration,
) -> Result<()> {
    // Relay the first available bytes untouched. This does not inspect
    // certificates, HTTP requests, the player or the user's browsing state.
    let mut chunk = [0; 4096];
    let n = timeout(limit, remote.read(&mut chunk))
        .await
        .map_err(|_| "first-timeout")?
        .map_err(|_| "remote")?;
    if n == 0 {
        return Err("closed");
    }
    local.write_all(&chunk[..n]).await.map_err(|_| "closed")
}

async fn session(
    mut local: UnixStream,
    net: Arc<Tunnel>,
    progress: Arc<FirstResponse>,
) -> Result<()> {
    let (host, hello) = timeout(Duration::from_secs(7), check_sni(&mut local))
        .await
        .map_err(|_| "late-hello")??;
    progress.requested.notify_one();
    let mut remote = net.dial(host).await?;
    remote.write_all(&hello).await.map_err(|_| "send")?;
    drop(hello);
    forward_start(&mut remote, &mut local, Duration::from_secs(18)).await?;
    progress.answered.notify_one();
    let _ = copy_bidirectional(&mut local, &mut remote).await;
    Ok(())
}

async fn serve(panel: Panel, net: Arc<Tunnel>) -> Result<()> {
    let listener = listener()?;
    timeout(Duration::from_secs(10), preflight(&net))
        .await
        .map_err(|_| "preflight-timeout")??;
    let limit = Arc::new(Semaphore::new(MAX_STREAMS));
    let progress = Arc::new(FirstResponse::default());
    let stalled = progress.stalled(Duration::from_secs(35));
    tokio::pin!(stalled);
    println!("ready");
    loop {
        // Keep a bounded number of workers. If a prior stream is still
        // draining, let the socket backlog absorb the short overlap.
        let permit = tokio::select! {
            _ = &mut stalled => return Err("no-reply"),
            slot = limit.clone().acquire_owned() => slot.map_err(|_| "closed")?,
        };
        let (c, _) = tokio::select! {
            _ = &mut stalled => return Err("no-reply"),
            socket = listener.accept() => socket.map_err(|_| "accept")?,
        };
        if !panel.accepts(&c) {
            continue;
        }
        let cloned = net.clone();
        let progress = progress.clone();
        tokio::spawn(async move {
            let _permit = permit;
            let _ = session(c, cloned, progress).await;
        });
    }
}

async fn run(panel: Panel) -> Result<()> {
    let mut input = tokio::io::stdin();
    let mut b = [0u8; 1];
    let mut term = tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
        .map_err(|_| "signal")?;
    let stop = async {
        tokio::select! {
         _=input.read(&mut b)=>{},
         _=term.recv()=>{},
         _=tokio::signal::ctrl_c()=>{},
        }
    };
    tokio::pin!(stop);
    // The panel forwards data only after preflight and route selection.
    let net = tokio::select! {
     _=&mut stop=>return Ok(()),
     r=timeout(Duration::from_secs(20),Tunnel::new())=>r.map_err(|_|"deadline")??
    };
    let net = Arc::new(net);
    let result = tokio::select! {
     r=serve(panel,net.clone())=>r,
     _=&mut stop=>Ok(()),
    };
    let _ = timeout(Duration::from_secs(3), net.shutdown()).await;
    result
}
// The host invokes this only in a dedicated, unprivileged child with a
// private home directory. Closing its input stops both startup and serving.
#[no_mangle]
pub extern "C" fn vetra_kick_relay(parent: i32, owner: u32) {
    if parent <= 1 || owner == 0 {
        std::process::exit(64);
    }
    child(Panel {
        pid: parent,
        uid: owner,
    });
}

#[tokio::main(flavor = "multi_thread", worker_threads = 2)]
async fn child(panel: Panel) {
    let _ = rustls::crypto::ring::default_provider().install_default();
    // The parent consumes only these status codes. No addresses or SDK
    // error descriptions cross the process boundary.
    let code = match run(panel).await {
        Ok(()) => 0,
        Err("no-reply") => 4,
        // A stalled entry has not sent any application data or TLS probe.
        Err("entry-timeout") => 5,
        Err("certificate" | "preflight-timeout" | "remote" | "connect" | "denied") => 3,
        Err(_) => 2,
    };
    // stdin reads run on a blocking thread. Exit after SDK shutdown even
    // when an input producer has stopped responding.
    std::process::exit(code);
}

#[cfg(test)]
mod tests {
    use super::*;
    #[tokio::test]
    async fn startup_timer_armed_only_during_first_response() {
        let p = FirstResponse::default();
        let stalled = p.stalled(Duration::from_millis(12));
        tokio::pin!(stalled);
        let budget = Duration::from_millis(40);
        assert!(timeout(budget, &mut stalled).await.is_err());
        p.requested.notify_one();
        assert!(timeout(Duration::from_secs(1), &mut stalled).await.is_ok());

        let answered = FirstResponse::default();
        answered.requested.notify_one();
        answered.answered.notify_one();
        assert!(timeout(budget, answered.stalled(Duration::from_millis(5)))
            .await
            .is_err());
    }
    #[tokio::test]
    async fn first_bytes_intact_and_stall_is_bounded() {
        let budget = Duration::from_secs(1);
        let (mut client, mut remote) = tokio::io::duplex(8192);
        let mut copied = Vec::new();
        assert_eq!(
            forward_start(&mut remote, &mut copied, Duration::from_millis(10)).await,
            Err("first-timeout")
        );
        let data = [123; 5171];
        client.write_all(&data).await.unwrap();
        client.shutdown().await.unwrap();
        forward_start(&mut remote, &mut copied, budget)
            .await
            .unwrap();
        remote.read_to_end(&mut copied).await.unwrap();
        assert_eq!(copied, data);
        assert_eq!(
            forward_start(&mut remote, &mut copied, budget).await,
            Err("closed")
        );
    }
    #[tokio::test]
    async fn unix_peer_must_be_the_panel() {
        let path = format!("p-{}.sock", std::process::id());
        let server = UnixListener::bind(&path).unwrap();
        let client = UnixStream::connect(&path).await.unwrap();
        let (c, _) = server.accept().await.unwrap();
        std::fs::remove_file(&path).unwrap();
        let uid = c.peer_cred().unwrap().uid();
        let panel = Panel {
            pid: std::process::id() as i32,
            uid,
        };
        assert!(panel.accepts(&c));
        assert!(panel.accepts(&client));
        assert!(!Panel {
            pid: panel.pid + 1,
            uid
        }
        .accepts(&c));
        assert!(!Panel {
            pid: panel.pid,
            uid: uid.wrapping_add(1)
        }
        .accepts(&c));
        assert!(!Panel { pid: 1, uid }.accepts(&c));
    }

    #[tokio::test]
    async fn no_http_proxy_commands() {
        for raw in [
            "GET / HTTP/1.1\r\n\r\n",
            "CONNECT kick.com:443 HTTP/1.1\r\nHost: kick.com:443\r\n\r\n",
            "CONNECT web.kick.com:443 HTTP/1.1\r\nHost: web.kick.com:443\r\n\r\n",
        ] {
            assert!(check_sni(&mut raw.as_bytes()).await.is_err());
        }
    }

    fn hello(name: &'static str) -> Vec<u8> {
        let _ = rustls::crypto::ring::default_provider().install_default();
        let cfg = rustls::ClientConfig::builder()
            .with_root_certificates(rustls::RootCertStore::empty())
            .with_no_client_auth();
        let mut c = rustls::ClientConnection::new(Arc::new(cfg), name.try_into().unwrap()).unwrap();
        let mut out = Vec::new();
        c.write_tls(&mut out).unwrap();
        out
    }
    #[tokio::test]
    async fn hello_intact() {
        for name in [API, SITE] {
            let mut data = hello(name);
            let expected = data.clone();
            data.extend_from_slice(b"test-follows");
            let mut src = data.as_slice();
            assert_eq!(check_sni(&mut src).await.unwrap(), (name, expected));
            assert_eq!(src, b"test-follows");
        }
    }
    #[tokio::test]
    async fn reject_other_names() {
        for name in [
            "kick.com.attacker.invalid",
            "player.kick.com",
            "www.kick.com",
            "web.kick.com.sample.invalid",
            "other.invalid",
            "example.org",
        ] {
            let data = hello(name);
            assert!(check_sni(&mut data.as_slice()).await.is_err());
        }
    }
    #[tokio::test]
    async fn fail_closed() {
        for raw in [
            b"GET / HTTP/1.1".as_slice(),
            b"\x16\x03\x03\xff\xff",
            b"\x16\x03\x03\x00\x02\x00\x00",
            b"",
            b"\x16\x03\x03\x40\x00",
        ] {
            assert!(check_sni(&mut &raw[..]).await.is_err());
        }
    }
    #[tokio::test]
    async fn record_boundaries() {
        let hello = hello(API);
        fn record(slice: &[u8]) -> Vec<u8> {
            let mut r = vec![22, 3, 1];
            r.extend_from_slice(&(slice.len() as u16).to_be_bytes());
            r.extend_from_slice(slice);
            r
        }
        let mut parts = record(&hello[5..19]);
        parts.extend_from_slice(&record(&hello[19..]));
        assert_eq!(
            check_sni(&mut parts.as_slice()).await.unwrap(),
            (API, parts)
        );
    }
}
