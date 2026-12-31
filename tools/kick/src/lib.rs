//! Experimental browser session relay. Only the two public Kick hosts on HTTPS.
//! No root, system proxy, credentials, application TLS termination, or persisted identity.
mod requester;

use requester::{Stream, Tunnel};
use rustls::server::Acceptor;
use std::{io::Cursor, net::Ipv4Addr, sync::Arc, time::Duration};
use tokio::{
    io::{copy_bidirectional, AsyncReadExt, AsyncWriteExt},
    net::{TcpListener, TcpStream},
    sync::{Mutex, Notify, Semaphore},
    time::timeout,
};
type Result<T> = std::result::Result<T, &'static str>;
const MAX_HEAD: usize = 8192;
const MAX_TLS: usize = 65536;
const API: &str = "web.kick.com";
const SITE: &str = "kick.com";
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum Scope {
    Api,
    Both,
}
impl Scope {
    fn permitted(self, host: &str) -> bool {
        host == API || (self == Scope::Both && host == SITE)
    }
}

fn parse_header(bytes: &[u8], scope: Scope) -> Result<&'static str> {
    if !bytes.ends_with(b"\r\n\r\n") || bytes.len() > MAX_HEAD {
        return Err("header");
    }
    let s = std::str::from_utf8(&bytes[..bytes.len() - 4]).map_err(|_| "header")?;
    let mut lines = s.split("\r\n");
    let h = match lines.next() {
        Some("CONNECT web.kick.com:443 HTTP/1.1") => API,
        Some("CONNECT kick.com:443 HTTP/1.1") => SITE,
        _ => return Err("target"),
    };
    if !scope.permitted(h) {
        return Err("scope");
    }
    let mut seen = false;
    for line in lines {
        let (name, value) = line.split_once(':').ok_or("header")?;
        if name.is_empty()
            || !name.bytes().all(|c| c.is_ascii_alphanumeric() || c == b'-')
            || !value.bytes().all(|c| c.is_ascii_graphic() || c == b' ')
        {
            return Err("syntax");
        }
        match name.to_ascii_lowercase().as_str() {
            "host" => {
                if seen || value.trim() != format!("{h}:443") {
                    return Err("host");
                }
                seen = true
            }
            "connection" | "proxy-connection" | "user-agent" | "accept" | "accept-encoding"
            | "accept-language" => {}
            _ => return Err("header-name"),
        }
    }
    if !seen {
        return Err("host");
    }
    Ok(h)
}
async fn accept_header(c: &mut TcpStream, scope: Scope) -> Result<&'static str> {
    let mut buf = [0u8; MAX_HEAD];
    let mut len = 0;
    while len < buf.len() {
        let n = c.read(&mut buf[len..]).await.map_err(|_| "read")?;
        if n == 0 {
            return Err("closed");
        }
        len += n;
        if buf[..len].windows(4).any(|w| w == b"\r\n\r\n") {
            return parse_header(&buf[..len], scope);
        }
    }
    Err("oversize")
}
// Parse only enough of the original ClientHello to verify its destination.
// The unmodified records go to Kick. The browser verifies the server certificate.
async fn check_sni(c: &mut (impl tokio::io::AsyncRead + Unpin), host: &str) -> Result<Vec<u8>> {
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
                if ok.client_hello().server_name() != Some(host) {
                    return Err("other-sni");
                }
                if rd.position() as usize != n + 5 {
                    return Err("extra");
                }
                return Ok(buf);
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

async fn preflight(net: &Tunnel, scope: Scope) -> Result<()> {
    let roots = rustls::RootCertStore::from_iter(webpki_roots::TLS_SERVER_ROOTS.iter().cloned());
    let config = rustls::ClientConfig::builder()
        .with_root_certificates(roots)
        .with_no_client_auth();
    let connector = tokio_rustls::TlsConnector::from(Arc::new(config));
    let api = verify_route(net, API, connector.clone());
    if scope == Scope::Both {
        tokio::try_join!(api, verify_route(net, SITE, connector))?;
    } else {
        api.await?;
    }
    Ok(())
}

// Keep the first application stream separate from the certificate check.
// Only the browser sends TLS records on this connection.
struct Initial<S> {
    host: &'static str,
    stream: Mutex<Option<S>>,
}

impl<S> Initial<S> {
    async fn take(&self, host: &str) -> Option<S> {
        if self.host == host {
            self.stream.lock().await.take()
        } else {
            None
        }
    }
}

// Do not close a browser while the user is still on its welcome screen.
// Only arm the timer after an allowed ClientHello. An established stream
// disables it permanently, including while the viewer pauses a video.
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
    mut local: TcpStream,
    scope: Scope,
    net: Arc<Tunnel>,
    first: Arc<Initial<Stream>>,
    progress: Arc<FirstResponse>,
) -> Result<()> {
    let host = timeout(Duration::from_secs(8), accept_header(&mut local, scope))
        .await
        .map_err(|_| "timeout")??;
    local
        .write_all(b"HTTP/1.1 200 Connection Established\r\n\r\n")
        .await
        .map_err(|_| "closed")?;
    let hello = timeout(Duration::from_secs(7), check_sni(&mut local, host))
        .await
        .map_err(|_| "late-hello")??;
    if host == first.host {
        progress.requested.notify_one();
    }
    let mut remote = match first.take(host).await {
        Some(stream) => stream,
        None => net.dial(host).await?,
    };
    remote.write_all(&hello).await.map_err(|_| "send")?;
    forward_start(&mut remote, &mut local, Duration::from_secs(18)).await?;
    if host == first.host {
        progress.answered.notify_one();
    }
    let _ = copy_bidirectional(&mut local, &mut remote).await;
    Ok(())
}

async fn serve(scope: Scope, net: Arc<Tunnel>) -> Result<()> {
    let host = if scope == Scope::Both { SITE } else { API };
    timeout(Duration::from_secs(10), preflight(&net, scope))
        .await
        .map_err(|_| "preflight-timeout")??;
    let first = Arc::new(Initial {
        host,
        stream: Mutex::new(Some(net.dial(host).await?)),
    });
    let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0))
        .await
        .map_err(|_| "bind")?;
    let port = listener.local_addr().map_err(|_| "addr")?.port();
    let limit = Arc::new(Semaphore::new(12));
    let progress = Arc::new(FirstResponse::default());
    let stalled = progress.stalled(Duration::from_secs(35));
    tokio::pin!(stalled);
    println!("ready {}", port);
    loop {
        let (c, peer) = tokio::select! {
            _ = &mut stalled => return Err("no-reply"),
            socket = listener.accept() => socket.map_err(|_| "accept")?,
        };
        if !peer.ip().is_loopback() {
            continue;
        }
        let Ok(permit) = limit.clone().try_acquire_owned() else {
            continue;
        };
        let cloned = net.clone();
        let first = first.clone();
        let progress = progress.clone();
        tokio::spawn(async move {
            let _permit = permit;
            let _ = c.set_nodelay(true);
            let _ = session(c, scope, cloned, first, progress).await;
        });
    }
}

async fn run(scope: Scope) -> Result<()> {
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
    // The browser opens only after the SDK and the TLS checks are ready.
    let net = tokio::select! {
     _=&mut stop=>return Ok(()),
     r=timeout(Duration::from_secs(20),Tunnel::new())=>r.map_err(|_|"deadline")??
    };
    let net = Arc::new(net);
    let result = tokio::select! {
     r=serve(scope,net.clone())=>r,
     _=&mut stop=>Ok(()),
    };
    let _ = timeout(Duration::from_secs(3), net.shutdown()).await;
    result
}
// The host invokes this only in a dedicated, unprivileged child with a
// private home directory. Closing its input stops both startup and serving.
#[no_mangle]
pub extern "C" fn vetra_kick_relay(scope: u8) {
    match scope {
        1 => child(Scope::Api),
        2 => child(Scope::Both),
        _ => std::process::exit(64),
    }
}

#[tokio::main(flavor = "multi_thread", worker_threads = 2)]
async fn child(scope: Scope) {
    let _ = rustls::crypto::ring::default_provider().install_default();
    // The parent consumes only these status codes. No addresses or SDK
    // error descriptions cross the process boundary.
    let code = match run(scope).await {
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
    async fn first_connection_is_bound_to_one_host() {
        let first = Initial {
            host: SITE,
            stream: Mutex::new(Some(42)),
        };
        assert_eq!(first.take(API).await, None);
        assert_eq!(first.take("other.invalid").await, None);
        let (a, b) = tokio::join!(first.take(SITE), first.take(SITE));
        assert_eq!(a.xor(b), Some(42));
        assert_eq!(first.take(SITE).await, None);
    }
    #[test]
    fn strict() {
        let a=b"CONNECT web.kick.com:443 HTTP/1.1\r\nHost: web.kick.com:443\r\nProxy-Connection: keep-alive\r\n\r\n";
        assert_eq!(parse_header(a, Scope::Api), Ok(API));
        let s = b"CONNECT kick.com:443 HTTP/1.1\r\nHost: kick.com:443\r\n\r\n";
        assert!(parse_header(s, Scope::Api).is_err());
        assert_eq!(parse_header(s, Scope::Both), Ok(SITE));
        for bad in [
            "kick.com.attacker.invalid:443",
            "web.kick.com:80",
            "web.kick.com:443/",
            "127.0.0.1:443",
            "web.kick.com:443@evil",
            "web.kick.com.:443",
            "web.KICK.com:443",
            "kick.com:443\r\nX-Host: web.kick.com:443",
        ] {
            let x = format!("CONNECT {bad} HTTP/1.1\r\nHost: {bad}\r\n\r\n");
            assert!(parse_header(x.as_bytes(), Scope::Both).is_err());
        }
        for extra in [
            "\r\nHost: kick.com:443",
            "\r\nAuthorization: example",
            "\r\nTransfer-Encoding: chunked",
            "\r\nContent-Length: 1",
            "\nBad: X",
            "\r\nCookie: foo",
        ] {
            let x = format!("CONNECT kick.com:443 HTTP/1.1\r\nHost: kick.com:443{extra}\r\n\r\n");
            assert!(parse_header(x.as_bytes(), Scope::Both).is_err());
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
            assert_eq!(check_sni(&mut src, name).await.unwrap(), expected);
            assert_eq!(src, b"test-follows");
        }
    }
    #[tokio::test]
    async fn reject_other_names() {
        for name in [
            SITE,
            "web.kick.com.sample.invalid",
            "other.invalid",
            "example.org",
        ] {
            let data = hello(name);
            assert!(check_sni(&mut data.as_slice(), API).await.is_err());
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
            assert!(check_sni(&mut &raw[..], API).await.is_err());
        }
        for value in [
            "",
            "CONNECT web.kick.com:443 HTTP/1.1\r\n\r\n",
            "CONNECT web.kick.com:443 HTTP/1.1\r\nHost: kick.com:443\r\n\r\n",
            "CONNECT web.kick.com:443 HTTP/1.1\r\nHost: web.kick.com:443\r\n\r\nGET",
        ] {
            assert!(parse_header(value.as_bytes(), Scope::Api).is_err());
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
        assert_eq!(check_sni(&mut parts.as_slice(), API).await.unwrap(), parts);
    }
}
