<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/guide-assets/cover-dark.png">
  <img src="docs/guide-assets/cover-light.png" alt="Vetra for macOS. The overview shows the current profile and individual connectivity checks." width="1280">
</picture>

<p align="center">
  <strong><a href="https://github.com/lemmabaker/Vetra/releases/download/v1.11.0/Vetra-1.11.0-macOS-universal.dmg">Download DMG</a></strong> ·
  <a href="https://github.com/lemmabaker/Vetra/releases/tag/v1.11.0">Release 1.11.0</a> ·
  <a href="README.md">Русский</a> ·
  <a href="PRIVACY.md">Privacy</a> ·
  <a href="SECURITY.md">Security</a> ·
  <a href="THIRD_PARTY.md">Dependencies</a>
</p>

**Vetra** is a Russian-language macOS menu bar app for networks that filter traffic by domain or protocol. It processes selected outgoing IPv4 packets on the Mac and remembers a working profile for each network. The basic mode requires no account, VPN or remote relay. Sites can still see your public IP.

**Experimental branch 1.11.1.** A [local test build](tools/kick/README.md) offers a separate Kick session through Nym. A playback test in a disposable Yandex Browser profile loaded both the live stream and the sidebar. The first page may take over a minute to load. Availability depends on network conditions, exit location and Kick policy. Read the [privacy notes](PRIVACY.md#kick). Download links point to stable release 1.11.0.

## Start a session

Use **macOS 14 or newer** on Apple Silicon or Intel, with IPv4 over Wi-Fi or Ethernet and permission to approve an administrator prompt for the main mode. For the standalone Telegram proxy, skip steps 3 and 4.

> [!IMPORTANT]
> The release is ad hoc signed. It has no Developer ID signature or Apple notarization. Verify the source and checksum before granting privileges. [How macOS checks apps](https://support.apple.com/guide/mac-help/mh40616/mac)

1. [Download Vetra for Mac](https://github.com/lemmabaker/Vetra/releases/download/v1.11.0/Vetra-1.11.0-macOS-universal.dmg) and verify its SHA-256 against the [release notes](https://github.com/lemmabaker/Vetra/releases/tag/v1.11.0). One DMG works on both Apple Silicon and Intel.
2. Quit Vetra and other zapret tools. Open the DMG and **drag Vetra into Applications**. Wait for the copy to finish and eject the Vetra disk in Finder.
3. Open Vetra from Applications. Choose **V → Включить обход** in the menu bar. Review the DNS prompt. On a shared Mac, select **Только системный DNS**. Only enter the administrator password in the macOS prompt.
4. Choose **Проверить сервисы** to run the checks, then test the actual operation, such as video playback. Closing the main window keeps the menu available.

```sh
shasum -a 256 Vetra-1.11.0-macOS-universal.dmg
```

The ZIP contains the same app. If you already have 1.11.0, you can skip reinstalling it. For the ZIP, change the extension in the command above, verify it, extract the app and move it to Applications. In release 1.11.0, `shasum -a 256 -c SHA256SUMS.txt` checks the DMG, app ZIP, source ZIP, PDF and signed update manifest. A checksum from the same source can detect corruption but cannot establish the publisher’s identity.

## Telegram through your own VPS

You need a trusted SSH server with TCP forwarding enabled. This feature runs as the current Mac user and requires no administrator privileges, remote software installation or changes to the system proxy.

1. Select **V → Telegram → Настроить VPS**. Enter the server address, SSH port and SSH username. The local port defaults to `17890`.
2. Select a password, a private key file or an SSH agent and click **Подключить**. Compare the server key fingerprint with a trusted source, such as the hosting console, before approving the first connection.
3. Click **Добавить в Telegram** and confirm in your Telegram desktop client. If the handler cannot be verified, use **Параметры SOCKS5** for manual setup. Open a chat to test the connection.

**Remember the password on this Mac** by selecting **Запомнить пароль в Связке ключей** in the native SSH prompt. After a successful connection, Vetra saves it in Keychain. When upgrading from 1.9.0, enter the password once. Your existing Telegram entry will still work.

If the proxy was active at exit and its password was saved, Vetra reconnects when launched. Choosing **V → Telegram → Отключить прокси** keeps it off until manually connected. To remove the saved password without deleting the profile, choose **Telegram → Забыть пароль**.

When the proxy is off, disable it in Telegram as well. The VPS operator can observe connection metadata. SSH passwords and private keys are never written to Vetra settings. The local SOCKS5 credentials and server profile stay on this Mac. The proxy accepts TCP to [Telegram networks](https://core.telegram.org/resources/cidr.txt) on ports 80, 443 and 5222. It does not cover UDP calls or Telegram Web. See the [Telegram setup guide](docs/GUIDE-RU.md#telegram-через-свой-vps).

## What changes on your Mac

- The main mode uses PF, utun and BPF. Processing is scoped to the current user and physical network interface. IPv6 is outside the processing path.
- Supplemental DNS settings affect **all users on the Mac** for the selected domains. System DNS only mode disables those settings and clears the optional external routes.
- Background checks contact Apple, YouTube, Discord and sites you select. You can turn them off. The app does not send telemetry, browsing history or diagnostics to the project maintainers.
- Twitch HD, Twitch 2K and off-network DNS fallback for Roblox thumbnails start disabled. HD sends the playlist connection through XBox DNS. 2K adds **all** connections to Twitch's GraphQL API. The provider can see IP, domain and timing information. Video segments travel directly. Quality depends on source availability, codec support, region and account access.

[Network requests and stored data](PRIVACY.md) · [Trust boundaries](SECURITY.md) · [User guide in Russian](docs/GUIDE-RU.md)

## Profiles and troubleshooting

The catalogue contains **40 profiles**. The app tests alternatives after repeated failures. General and ALT14 include a dedicated HTTP/3 rule for YouTube video servers. No proxy or VPS is required. If YouTube pages load but videos stall, choose **Проба YouTube на 90 секунд** in the menu. Test playback and seeking, then select **Оставить** to keep the change. The previous profile returns automatically if you do nothing.

For Kick, keep **Roblox, Twitch и Kick напрямую** enabled. This covers the page, assets, player and chat. If you have explicitly added `kick.com` for processing, remove it from that list and reload the page.

For Discord, compare the site, gateway and attachment checks. For Roblox, compare the launcher and thumbnail results. For Twitch, test a live stream and a recording separately. A successful connectivity test does not guarantee playback, a voice call or a game session.

## Update, rollback and removal

Use **V → Проверить обновления…** or the matching button in Settings. Turn on **Обновления в фоне** for a daily metadata check while Vetra is running. Click **Скачать** to download a signed update. The app verifies the ZIP and waits for **Установить и перезапустить** before restarting. You can postpone installation until you quit. Turn the network service back on after the restart.

Updates require no GitHub account, password or token. To switch from a version older than 1.11.0, quit Vetra from its menu and replace the app in the same folder once with a [public release](https://github.com/lemmabaker/Vetra/releases/latest). Future updates will use the new channel.

Keep a verified DMG or ZIP in case you need to revert. [Releases](https://github.com/lemmabaker/Vetra/releases) starts with 1.11.0. Save your domain lists, verify the SHA-256, quit Vetra, replace the app and check your DNS preferences. Turn the service back on and run **V → Проверить сервисы**.

To remove local data, disable launch at login, save any domains you need and select **Настройки → Удалить данные**. Quit Vetra and move it to the Trash.

## Build from source

Install Apple Command Line Tools, a patched Go 1.26 or newer and Python 3.9+. Version 1.11.0 was built with Go 1.27.5. All source dependencies are included. Run as a regular user from the repository root.

```sh
export GOPROXY=off GOTOOLCHAIN=local
python3 -B scripts/release_files.py
go test -mod=vendor -count=1 ./...
python3 -B scripts/build.py
python3 -B scripts/test-bundle.py build/Vetra-1.11.0-macOS-universal.zip
sh scripts/check-macos.sh build/Vetra.app
```

The last command needs a graphical session. It checks signatures, UI and engine startup without enabling traffic interception. See [release checks](docs/RELEASE.md) and [contributing](CONTRIBUTING.md).

## Credits

- [Telegram proxy documentation](https://core.telegram.org/proxy), [SOCKS5 links](https://core.telegram.org/api/links#socks5-proxy-links), and [Go SSH](https://pkg.go.dev/golang.org/x/crypto/ssh) underpin the optional VPS feature.
- [Flowseal for Windows](https://github.com/Flowseal/zapret-discord-youtube) supplies the 24 base profiles, lists and protocol data from version 2.0.0. The importer parses the batch files as data.
- [Flowseal for Mac](https://github.com/Flowseal/zapret-mac-discord-youtube) informed the design of the macOS port.
- [bol-van/zapret2](https://github.com/bol-van/zapret2) provides the nfqws2 engine and Lua libraries. This release uses zapret2 1.0.9.
- [Zapret2Mac](https://github.com/ProxedService/zapret2-mac) provided the basis for the utun and BPF adaptation. [LuaJIT](https://github.com/LuaJIT/LuaJIT) runs the Lua code.

Vetra adds twelve YouTube delivery variants and four Discord variants. See the [profile catalogue](docs/RESEARCH.md) and [pinned revisions and notices](THIRD_PARTY.md).

Vetra's own code is licensed under [MIT](LICENSE). Third-party licenses remain in effect. This is an independent project. Review any diagnostic report before sharing it and use the [private reporting process](SECURITY.md) for security issues.
