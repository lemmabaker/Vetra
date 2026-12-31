# Состав и лицензии

[MIT для Vetra](LICENSE) распространяется на собственные материалы проекта. Права на заимствованные компоненты сохраняются у их авторов. Копии уведомлений находятся в [licenses](licenses) и в каталоге `Contents/Resources/Licenses` собранного приложения.

## Сетевое ядро и данные

| Компонент | Использование | Условия |
|---|---|---|
| [zapret2 1.0.9](https://github.com/bol-van/zapret2/tree/7ed891086e276c9b749825d4d4b4d4e23180a593) | Выборка исходников nfqws2, Lua-библиотеки. Изменения для macOS применяются при сборке | [MIT](licenses/zapret2.txt) |
| [RFC 6234](third_party/zapret2/nfq2/crypto/sha.h) | Уведомление IETF Trust в составе кода zapret2 | [Условия IETF Trust](licenses/IETF-RFC6234.txt) |
| [kavl.h](third_party/zapret2/nfq2/kavl.h) | Деревья поиска Attractive Chaos | [MIT](licenses/kavl.txt) |
| [LuaJIT](https://github.com/LuaJIT/LuaJIT/tree/b82d612fe6d4d9901e63cb9fb9d7ddd201b03180) | Статическая библиотека, сборка отдельно для каждой архитектуры | [COPYRIGHT](licenses/LuaJIT.txt) |
| [Flowseal 2.0.0 для Windows](https://github.com/Flowseal/zapret-discord-youtube/tree/7c8937de28e0cf6534e565f2ee3820450018e7f0) | 24 базовых рецепта, списки, бинарные образцы протоколов и Lua | [MIT](licenses/Flowseal-Windows.txt) |
| [Flowseal для Mac](https://github.com/Flowseal/zapret-mac-discord-youtube/tree/94c3b5125b4904ce2f6aec0e2197fe17f2fadf14) | Архитектурный ориентир и основа порта | [MIT](licenses/Flowseal-Mac.txt) |
| [Zapret2Mac](https://github.com/ProxedService/zapret2-mac/tree/5175e24b57a6c9c74ed187c07844f8c40b810f14) | Адаптированный порт utun/BPF и патч в `packaging/port` | [MIT](licenses/Zapret2Mac.txt) |

В поставку не входят исполняемые файлы Windows и заголовки WinDivert. Файлы `internal/packet/data/bin/*.bin` — фиксированные данные для протоколов. Они не запускаются как программы. Специальные уведомления RFC и kavl сохранены также в исходных заголовках.

В патче совместимости macOS исходные и конечные адреса упакованных заголовков IPv6 копируются в выровненные локальные переменные перед расчётом контрольных сумм TCP, UDP и ICMPv6. Исходные файлы в `third_party/zapret2` остаются без изменений.

## Библиотеки и интерфейс

| Компонент | Версия или источник | Лицензия |
|---|---|---|
| Стандартная библиотека и runtime Go | [Go 1.27.5](https://go.dev/dl/) для выпуска | [BSD](licenses/Go.txt) |
| purego | [v0.11.3](https://github.com/ebitengine/purego/tree/v0.11.3) | [Apache 2.0](licenses/purego.txt) |
| Gorilla WebSocket | [v1.5.3](https://github.com/gorilla/websocket/tree/v1.5.3) | [BSD](licenses/GorillaWebsocket.txt) |
| quic-go | [v0.67.0](https://github.com/quic-go/quic-go/tree/v0.67.0) | [MIT](licenses/quic-go.txt) |
| golang.org/x/net | [v0.65.0](https://pkg.go.dev/golang.org/x/net@v0.65.0) | [BSD](licenses/x-net.txt) |
| golang.org/x/sys | [v0.51.0](https://pkg.go.dev/golang.org/x/sys@v0.51.0) | [BSD](licenses/x-sys.txt) |
| golang.org/x/crypto, включая ssh и ssh/agent | [v0.61.0](https://pkg.go.dev/golang.org/x/crypto@v0.61.0) | [BSD](licenses/x-crypto.txt) |
| Onest Variable | [Onest](https://github.com/simpals/onest) | [SIL OFL 1.1](licenses/Onest.txt) |
| Lucide и соответствующие исходные контуры Feather | [Lucide](https://github.com/lucide-icons/lucide) | [ISC и MIT](licenses/Lucide.txt) |

Системные фреймворки и символы AppKit загружаются из установленной macOS. Названия сторонних платформ и знаки сервисов обозначают совместимость. Проект не связан с владельцами этих платформ.

## Подключение Telegram

В режиме «Без VPS» использована схема [Flowseal/tg-ws-proxy](https://github.com/Flowseal/tg-ws-proxy/tree/22e3bb111c68856f873bd1514be59afadc07e605) из файлов `proxy/tg_ws_proxy.py`, `proxy/utils.py` и `proxy/config.py`. Copyright (c) 2026 Flowseal, [лицензия MIT](licenses/Flowseal-TG-WS-Proxy.txt). Текст лицензии включён в приложение. В [реализации на Go](internal/telegram/mtproto.go) адаптированы начальный заголовок MTProxy, выбор дата-центра, медиасоединения и преобразование транспортных потоков. [Подключение](internal/telegram/ws.go) использует Gorilla WebSocket, проверяет имя и сертификат сервера и ограничивает адреса сетями Telegram. Python, списки промежуточных прокси, внешние работники и обновления исходного приложения в поставку не входят.

Спецификации Telegram описывают [транспорт MTProto](https://core.telegram.org/mtproto/mtproto-transports#transport-obfuscation), [двоичный WebSocket поверх HTTPS](https://core.telegram.org/mtproto/transports#websocket-over-https) и [ссылки MTProxy](https://core.telegram.org/api/links#mtproxy-links).

В [списке разрешённых назначений](internal/telegram/socks.go) зафиксированы 14 [сетей Telegram](https://core.telegram.org/resources/cidr.txt). Используются три документированных [TCP-порта](https://core.telegram.org/mtproto/transports#tcp) и формат [локальной ссылки SOCKS5](https://core.telegram.org/api/links#socks5-proxy-links). При обновлении перепроверьте диапазоны по первоисточнику. Список не обновляется при запуске. Клиент Telegram и сервер SSH в дистрибутив не входят.

## Проверка происхождения

Файлы `go.mod` и `go.sum` фиксируют модули Go. Файл [components.sha256](packaging/components.sha256) фиксирует содержимое зависимостей, лицензий, исходных профилей и импортированных данных. Команда `sh scripts/sources.sh` по запросу получает четыре закреплённых репозитория и сравнивает их с локальным деревом. Для обычной сборки на Mac она не нужна.

## Дополнительная сборка Kick

Параметр `--kick-lab` добавляет [nym-sdk](https://crates.io/crates/nym-sdk/4.0.0) с [Network Requester](https://nym.com/docs/developers/rust/socks5) версии 4.0.0. Исходные фрагменты для применения изменений в `prepare.py` взяты из [проекта Nym](https://github.com/nymtech/nym) и используются для проверки точного совпадения. Манифесты этих библиотек указывают Apache-2.0. Копия текста лицензии есть в [licenses/purego.txt](licenses/purego.txt). [Описание локальных изменений](tools/kick/README.md) и [список версий](tools/kick/Cargo.lock) доступны для проверки. Сами библиотеки скачиваются при тестовой сборке и сохраняют свои лицензии.

Перед распространением бинарной сборки необходимо уточнить лицензии отдельных исходных файлов. Например, [манифест nym-node-requests](https://github.com/nymtech/nym/blob/fae2c2a0bb856f4be52d314dd1851ae4c50f92ae/nym-node/nym-node-requests/Cargo.toml#L7) наследует [Apache-2.0 из workspace](https://github.com/nymtech/nym/blob/fae2c2a0bb856f4be52d314dd1851ae4c50f92ae/Cargo.toml#L226), а [файл models.rs](https://github.com/nymtech/nym/blob/fae2c2a0bb856f4be52d314dd1851ae4c50f92ae/nym-node/nym-node-requests/src/api/v2/node/models.rs#L2) содержит заголовок GPL-3.0-only. Нужно определить, какие компоненты входят в бинарник, и подготовить соответствующие уведомления и исходные материалы. Публичный выпуск экспериментальной сборки не подготовлен.
