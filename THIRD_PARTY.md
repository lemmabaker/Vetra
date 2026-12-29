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

В [списке разрешённых назначений](internal/telegram/socks.go) зафиксированы 14 [сетей Telegram](https://core.telegram.org/resources/cidr.txt). Используются три документированных [TCP-порта](https://core.telegram.org/mtproto/transports#tcp) и формат [локальной ссылки SOCKS5](https://core.telegram.org/api/links#socks5-proxy-links). При обновлении перепроверьте диапазоны по первоисточнику. Список не обновляется при запуске. Клиент Telegram и сервер SSH в дистрибутив не входят.

## Проверка происхождения

Файлы `go.mod` и `go.sum` фиксируют модули Go. Файл [components.sha256](packaging/components.sha256) фиксирует содержимое зависимостей, лицензий, исходных профилей и импортированных данных. Команда `sh scripts/sources.sh` по запросу получает три закреплённых репозитория и сравнивает их с локальным деревом. Для обычной сборки на Mac она не нужна.
