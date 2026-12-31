//! Network Requester for one isolated Vetra browser process.
//! The SDK's local SOCKS endpoint is compiled as a bounded set of unnamed
//! Unix socket pairs. No SOCKS listener is exposed to other processes.
use super::{Result, Scope};
use nym_sdk::{
    mixnet::{MixnetClientBuilder, NetworkRequesterSelector, Socks5, Socks5MixnetClient},
    DebugConfig,
};
use nym_socks5_client_core::socks::server;
use std::{net::SocketAddr, time::Duration};
use tokio::{
    io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt},
    sync::Mutex,
    time::timeout,
};

pub(super) type Stream = tokio::net::UnixStream;

pub(super) struct Tunnel {
    owner: Mutex<Option<Socks5MixnetClient>>,
}

fn settings() -> DebugConfig {
    let mut settings = DebugConfig::default();
    settings.stats_reporting.enabled = false;
    settings.topology.minimum_gateway_performance = 95;
    settings
}

fn private_socks(address: String) -> Socks5 {
    let mut config = Socks5::new(address);
    config.send_anonymously = true;
    // Not bound by the patched SDK. Never use a fixed port, even as a label.
    config.bind_address = SocketAddr::from(([127, 0, 0, 1], 0));
    config
}

impl Tunnel {
    pub(super) async fn new() -> Result<Self> {
        let exit = NetworkRequesterSelector::in_countries(["CA"])
            .map_err(|_| "region")?
            .resolve()
            .await
            .map_err(|_| "directory")?;
        let client = MixnetClientBuilder::new_ephemeral()
            .socks5_config(private_socks(exit.to_string()))
            .force_tls(true)
            .debug_config(settings())
            .build()
            .map_err(|_| "client")?;
        // The parent can try another entry before launching the browser.
        // Leave time in its overall budget for both TLS confirmations.
        let online = timeout(
            Duration::from_secs(6),
            client.connect_to_mixnet_via_socks5(),
        )
        .await
        .map_err(|_| "entry-timeout")?
        .map_err(|_| "entry")?;
        // Never send a destination through a gateway with both roles.
        if online.nym_address().gateway() == exit.gateway()
            || timeout(Duration::from_secs(1), server::wait_ready())
                .await
                .is_err()
        {
            online.disconnect().await;
            return Err("unavailable");
        }
        Ok(Self {
            owner: Mutex::new(Some(online)),
        })
    }

    pub(super) async fn shutdown(&self) {
        let client = self.owner.lock().await.take();
        if let Some(client) = client {
            client.disconnect().await;
        }
    }

    pub(super) async fn dial(&self, host: &str) -> Result<Stream> {
        let mut pair = server::session_pair().map_err(|_| "pair")?;
        timeout(Duration::from_secs(3), negotiate(&mut pair, host))
            .await
            .map_err(|_| "connect")??;
        Ok(pair)
    }
}

// Limit this private protocol to the exact domains accepted by the HTTP and
// TLS gates. DNS for these names happens at the requester. The SOCKS reply
// only says that the SDK accepted the request. TLS preflight confirms reachability.
async fn negotiate(s: &mut (impl AsyncRead + AsyncWrite + Unpin), host: &str) -> Result<()> {
    if !Scope::Both.permitted(host) {
        return Err("target");
    }
    s.write_all(&[5, 1, 0]).await.map_err(|_| "hello")?;
    let mut reply = [0; 2];
    s.read_exact(&mut reply).await.map_err(|_| "reply")?;
    if reply != [5, 0] {
        return Err("auth");
    }
    let mut request = vec![5, 1, 0, 3, host.len() as u8];
    request.extend_from_slice(host.as_bytes());
    request.extend_from_slice(&443u16.to_be_bytes());
    s.write_all(&request).await.map_err(|_| "send")?;
    let mut answer = [0; 10];
    s.read_exact(&mut answer).await.map_err(|_| "answer")?;
    // The pinned client acknowledges with this fixed loopback placeholder.
    if answer != [5, 0, 0, 1, 127, 0, 0, 1, 0, 0] {
        return Err("denied");
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{API, SITE};
    use tokio::io::duplex;

    #[test]
    fn privacy_defaults() {
        let cfg = settings();
        assert!(!cfg.stats_reporting.enabled);
        assert!(cfg.topology.minimum_gateway_performance >= 95);
        assert!(!cfg.cover_traffic.disable_loop_cover_traffic_stream);
        assert!(!cfg.traffic.disable_main_poisson_packet_distribution);
        let socks = private_socks("example".to_string());
        assert!(socks.send_anonymously);
        assert!(socks.bind_address.ip().is_loopback());
        assert_eq!(socks.bind_address.port(), 0);
    }

    #[tokio::test]
    async fn pair_without_owner_is_unavailable() {
        assert!(server::session_pair().is_err());
    }

    #[tokio::test]
    async fn handshake_sends_only_one_name_and_port() {
        for name in [SITE, API] {
            let (mut client, mut peer) = duplex(64);
            let task = async {
                let mut hello = [0; 3];
                peer.read_exact(&mut hello).await.unwrap();
                assert_eq!(hello, [5, 1, 0]);
                peer.write_all(&[5, 0]).await.unwrap();
                let mut frame = vec![0; name.len() + 7];
                peer.read_exact(&mut frame).await.unwrap();
                assert_eq!(&frame[..5], &[5, 1, 0, 3, name.len() as u8]);
                assert_eq!(&frame[5..5 + name.len()], name.as_bytes());
                assert_eq!(&frame[5 + name.len()..], &[1, 187]);
                peer.write_all(&[5, 0, 0, 1, 127, 0, 0, 1, 0, 0, 42])
                    .await
                    .unwrap();
            };
            let (result, _) = tokio::join!(negotiate(&mut client, name), task);
            assert!(result.is_ok());
            assert_eq!(client.read_u8().await.unwrap(), 42);
        }
    }

    #[tokio::test]
    async fn reject_unknown_targets_before_writing() {
        for name in [
            "",
            "127.0.0.1",
            "localhost",
            "kick.com.",
            "kick.com:443",
            "kick.com\0",
            "cdn.kick.com",
            "web.kick.com.invalid",
            &"x".repeat(256),
        ] {
            let (mut client, mut peer) = duplex(64);
            let r = timeout(Duration::from_millis(100), negotiate(&mut client, name)).await;
            assert_eq!(r.unwrap(), Err("target"));
            drop(client);
            assert_eq!(peer.read(&mut [0]).await.unwrap(), 0);
        }
    }

    #[tokio::test]
    async fn reject_password_challenges_and_malformed_replies() {
        for (bytes, why) in [
            (&[5, 2][..], "auth"),
            (&[4, 0], "auth"),
            (&[5], "reply"),
            (&[5, 0, 5, 0], "answer"),
            (&[5, 0, 5, 1, 0, 1, 127, 0, 0, 1, 0, 0], "denied"),
            (&[5, 0, 5, 0, 0, 1, 192, 0, 2, 1, 0, 0], "denied"),
        ] {
            let (mut client, mut peer) = duplex(64);
            peer.write_all(bytes).await.unwrap();
            peer.shutdown().await.unwrap();
            assert_eq!(negotiate(&mut client, SITE).await, Err(why));
            drop(client);
            let mut sent = Vec::new();
            peer.read_to_end(&mut sent).await.unwrap();
            if why == "auth" || why == "reply" {
                assert_eq!(sent, [5, 1, 0]);
            }
        }
    }
}
