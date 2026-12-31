<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/guide-assets/cover-dark.png">
  <img src="docs/guide-assets/cover-light.png" alt="Vetra for macOS. Main window showing the selected network profile and service checks" width="1280">
</picture>

<p align="center">
  <strong><a href="https://github.com/lemmabaker/Vetra/releases/download/v1.12.0/Vetra-1.12.0-macOS-universal.dmg">Download Vetra 1.12.0 · DMG</a></strong> ·
  <a href="https://github.com/lemmabaker/Vetra/releases/tag/v1.12.0">Release notes</a> ·
  <a href="docs/GUIDE-RU.md">Guide (RU)</a> ·
  <a href="PRIVACY.md">Privacy (RU)</a> ·
  <a href="README.md">Русский</a>
</p>

# Vetra for macOS

Vetra helps you reach sites and apps when your provider filters traffic. It compares network profiles on your Mac, remembers a working choice for the current network and stays in the menu bar. Click **V** to control it with the main window closed.

**macOS 14 or later** · Apple Silicon and Intel · Russian interface

| Goal | Start here |
| --- | --- |
| Use Telegram on this Mac | [Connect without a VPS](#telegram-without-a-vps). No administrator access needed. |
| Use YouTube, Discord or other sites | [Start a network session](#network-session). Requires IPv4 and administrator approval. |
| Connect Telegram through your server | [Use your own VPS](#telegram-through-your-vps) over SSH. No software installation on the server. |
| Update Vetra 1.11.0 or later | Choose **V → Проверить обновления…** in the menu bar. |

## Install

1. Download the [universal DMG](https://github.com/lemmabaker/Vetra/releases/download/v1.12.0/Vetra-1.12.0-macOS-universal.dmg) and verify the checksum below.
2. Open the image, drag **Vetra** into **Applications** and eject the disk in Finder.
3. Launch Vetra from Applications. Look for **V** in the menu bar and choose a mode below.

> [!IMPORTANT]
> Vetra uses an ad hoc signature. The app has no Developer ID signature or Apple notarization. Verify the source before granting any permissions. Keep system protections enabled. [Apple’s guidance](https://support.apple.com/guide/mac-help/mh40616/mac)

<details>
<summary><strong>Verify the download</strong></summary>

Run this command in the folder containing the download.

```sh
shasum -a 256 Vetra-1.12.0-macOS-universal.dmg
```

Compare the result with the DMG entry in [SHA256SUMS.txt](https://github.com/lemmabaker/Vetra/releases/download/v1.12.0/SHA256SUMS.txt). Stop if they differ. Checksums from the same source can detect corruption. For independent verification, review the [security model](SECURITY.md) and source code.

The [app ZIP](https://github.com/lemmabaker/Vetra/releases/download/v1.12.0/Vetra-1.12.0-macOS-universal.zip) contains the same app. Replace `.dmg` with `.zip` in the command, verify the ZIP entry, extract it and move Vetra to Applications.

</details>

## Telegram without a VPS

Since **1.12.0**, Vetra includes a local MTProxy. It works independently of the main network session. You only need the Telegram app on the same Mac.

1. Choose **V → Telegram → Включить без VPS**.
2. Reopen **V → Telegram** and choose **Добавить в Telegram** under **Без VPS**. Confirm in Telegram.
3. Open a new message and load a photo. **Прокси готов** means the local listener is ready. **Telegram ответил** means a server has replied.

<p align="center">
  <img src="docs/guide-assets/telegram-local.png" width="680" alt="Vetra's Telegram tab with the local proxy selected">
</p>

The proxy listens on this Mac only. Vetra tries a verified secure WebSocket connection to Telegram and can fall back to direct MTProto over TCP if the WebSocket fails to open. Telegram sees your IP. Some data centers may be unreachable on your network, affecting attachments. Telegram Web and UDP calls are outside this mode.

If you leave the proxy on when quitting Vetra, it starts again on the next launch. When stopping it, disable its entry in Telegram too. If the link fails to open, use **Параметры MTProto** to configure the proxy manually. Keep the secret and any screenshots showing it private.

### Telegram through your VPS

In **Telegram → Свой VPS**, enter the SSH host, port and username. Choose a password, a key file or an SSH agent. Before trusting the server, compare its host key fingerprint with the one from your hosting provider’s console. Click **Добавить в Telegram** and confirm. Saving a password to the macOS Keychain is optional.

Both listeners can run at once. Select the connection you want in Telegram. [SOCKS5 setup and reconnection (RU)](docs/GUIDE-RU.md#telegram-через-свой-vps)

## Network session

1. Quit other zapret tools. Choose **V → Включить обход** and approve the macOS prompt. On a shared or managed Mac, select **Только системный DNS** for system DNS only.
2. Choose **V → Проверить сервисы**. Results appear in the **Доступно…** submenu.
3. Test the task you need in the actual app, such as playing a video and seeking forward. If it still fails, choose **V → Подобрать профиль** to compare profiles.

The [catalog](docs/RESEARCH.md) contains 40 profiles. You can select one specifically for YouTube. The main session handles outbound IPv4 traffic locally and keeps your public IP visible. Results depend on the network.

| Symptom | Try this |
| --- | --- |
| YouTube loads thumbnails but video stalls | Choose **Проба YouTube на 90 секунд**, refresh the tab and try seeking. The previous profile returns unless you confirm the new one. |
| Discord messages work but files fail | Compare the gateway and attachment checks. Test voice separately in Discord. |
| Roblox images fail | Compare **Запуск Roblox** and **Превью плейсов**. |
| A Twitch recording or Kick stream stalls | Enable **Roblox, Twitch и Kick напрямую** under **Стратегия**. Check the browser’s DNS settings and reload the tab. |
| A site is missing | Add its domain in **Сайты**. TLS checks are optional per site. |

**The public DMG and ZIP ship without Nym.** They include direct routing for Kick. The experimental route through third-party nodes requires a [separate build](tools/kick/README.md).

## Privacy

- macOS requests administrator approval for the network session. Temporary DNS rules can affect all users on the Mac. **Только системный DNS** disables these rules.
- Vetra installs no root certificate and sends no logs or site lists to its developers. Optional background checks contact test endpoints and sites you select.
- Twitch HD, Twitch 2K and external DNS for Roblox previews are off by default. Twitch HD sends the quality-list connection through XBox DNS. The 2K option also routes all `gql.twitch.tv` API connections through it. Available quality depends on the source, account, region and codec.

[Network requests and local storage (RU)](PRIVACY.md) · [Permissions and security (RU)](SECURITY.md)

## Updates and rollback

**V → Проверить обновления…** works without a GitHub account or token. Daily background checks are optional. Downloads start when you click. Vetra verifies the signed manifest and app ZIP before replacement. Approve the network session again after restarting. Versions before 1.11.0 need one manual upgrade.

To roll back, save your site lists. Disable the local MTProxy in Telegram before moving to a version older than 1.12.0. Download and verify a previous DMG, quit via **V → Выйти из Vetra**, replace the app in Applications, then check settings and connectivity.

[1.11.3](https://github.com/lemmabaker/Vetra/releases/tag/v1.11.3) · [1.11.2](https://github.com/lemmabaker/Vetra/releases/tag/v1.11.2) · [1.11.1](https://github.com/lemmabaker/Vetra/releases/tag/v1.11.1) · [1.11.0](https://github.com/lemmabaker/Vetra/releases/tag/v1.11.0) · [Changelog (RU)](CHANGELOG.md)

## Build and contribute

The standard build requires macOS, Apple Command Line Tools, a patched Go 1.26 or newer, and Python 3.9+. Version 1.12.0 uses Go 1.27.5. The repository includes the native engine sources and vendored Go dependencies. Run these commands from the repository root as a regular user.

```sh
export GOPROXY=off GOTOOLCHAIN=local
python3 -B scripts/release_files.py
go test -mod=vendor -count=1 ./...
python3 -B scripts/build.py
python3 -B scripts/test-bundle.py build/Vetra-1.12.0-macOS-universal.zip
sh scripts/check-macos.sh build/Vetra.app
```

The last check opens a test window in a graphical session. [Release process](docs/RELEASE.md) · [Contributing](CONTRIBUTING.md) · [Uninstall](docs/GUIDE-RU.md#поддержка-и-удаление)

Review **Журнал → Отчёт для GitHub** before sharing it. Remove IP addresses, private domains, server details and credentials. Report vulnerabilities [privately](SECURITY.md#сообщить-о-проблеме).

## Credits and licenses

- [Flowseal for Windows](https://github.com/Flowseal/zapret-discord-youtube) provided 24 base strategies from version 2.0.0, domain lists and protocol data. [Flowseal for Mac](https://github.com/Flowseal/zapret-mac-discord-youtube) informed the architecture.
- [zapret2](https://github.com/bol-van/zapret2), [Zapret2Mac](https://github.com/ProxedService/zapret2-mac) and [LuaJIT](https://github.com/LuaJIT/LuaJIT) provide the network engine, macOS port and Lua runtime.
- [Flowseal/tg-ws-proxy](https://github.com/Flowseal/tg-ws-proxy) informed the local Telegram mode. Vetra implements the [Telegram transport](https://core.telegram.org/mtproto/transports) in Go.

Vetra is an independent project. Original Vetra code is available under the [MIT license](LICENSE). [Third-party versions, changes and licenses](THIRD_PARTY.md)
