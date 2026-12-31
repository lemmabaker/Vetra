#!/usr/bin/env python3
"""Optional printable guide. Needs ReportLab and FontTools, independent of the app."""
from pathlib import Path
import tempfile
import os
import plistlib
from fontTools.ttLib import TTFont as Font
from fontTools.varLib.instancer import instantiateVariableFont
from reportlab.pdfgen.canvas import Canvas
from reportlab.lib.colors import HexColor
from reportlab.lib.pagesizes import A4
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont

base=Path(__file__).resolve().parents[1]
assets=base/"docs/guide-assets"
version=plistlib.loads((base/"packaging/Info.plist").read_bytes())["CFBundleShortVersionString"]
out=base/f"build/Vetra-{version}-Guide-RU.pdf"
if out.parent.is_symlink() or out.is_symlink() or out.exists() and out.stat().st_nlink!=1:
    raise ValueError("Unexpected output link")
out.parent.mkdir(exist_ok=True)
font_file=base/"packaging/web/Onest-Variable.ttf"
cmap=Font(font_file).getBestCmap()
with tempfile.TemporaryDirectory() as work:
    for label,w in [("Body",425),("Medium",585),("Title",650)]:
        f=instantiateVariableFont(Font(font_file),{"wght":w})
        f["name"].setName("Onest-"+label,6,3,1,0x409)
        path=Path(work)/(label+".ttf")
        f.save(path)
        pdfmetrics.registerFont(TTFont(label,str(path)))

W,H=A4
M=36
C=W-2*M
ink="#1b1d26"
grey="#505465"
accent="#56458e"
faint="#efedf9"
stroke="#dadde5"
os.environ.setdefault('SOURCE_DATE_EPOCH','1798448400')
c=Canvas(str(out),pagesize=A4,invariant=1,pageCompression=1,lang="ru-RU")
c.setTitle(f"Vetra {version} для Mac. Управление из строки меню")
c.setAuthor("Vetra contributors")
c.setCreator("Vetra · Руководство для macOS")
c.setSubject("Строка меню, обновления, Telegram без VPS и через SSH, Twitch 2K, Roblox и приватность")

def box(x,y,w,h,r=10,fill=faint):
    c.setFillColor(HexColor(fill))
    c.roundRect(x,H-y-h,w,h,r,fill=1,stroke=0)
def line(y):
    c.setLineWidth(.65)
    c.setStrokeColor(HexColor(stroke))
    c.line(M,H-y,W-M,H-y)
def text(s,x,y,size=11,font="Body",color=ink,align="left"):
    missing=[ch for ch in s if ord(ch) not in cmap]
    assert not missing,missing
    c.setFont(font,size)
    c.setFillColor(HexColor(color))
    width=pdfmetrics.stringWidth(s,font,size)
    if align=="right":x-=width
    if align=="center":x-=width/2
    assert 0<=x and x+width<W+1,(s,width)
    c.drawString(x,H-y-size*.84,s)
    return width
def para(s,x,y,w,size=11.2,lead=16.1,color=grey,limit=None):
    rows=[]
    for p in s.split("\n"):
        row=""
        for word in p.split(" "):
            proposed=(row+" "+word).strip()
            if pdfmetrics.stringWidth(proposed,"Body",size)>w and row:
                rows.append(row)
                row=word
            else:
                row=proposed
        if row:rows.append(row)
    if limit is not None:assert len(rows)<=limit,(len(rows),s)
    for i,row in enumerate(rows):
        assert pdfmetrics.stringWidth(row,"Body",size)<=w+1,row
        text(row,x,y+i*lead,size,"Body",color)
    return y+lead*len(rows)
def header(n):
    c.drawImage(str(assets/"icon.png"),M-4,H-60,38,38,mask="auto")
    text("Vetra",M+39,31,18,"Title")
    text("Руководство для Mac",W-M,34,10.6,"Medium",grey,"right")
    line(72)
    line(788)
    text(f"Vetra {version}   /   macOS 14 и новее",M,802,9.5,"Medium",grey)
    text(f"{n}   /   7",W-M,802,10,"Medium",grey,"right")
def step(n,title,info,y):
    box(M,y-2,27,27,13.5)
    text(str(n),M+13.5,y+5,12,"Title",accent,"center")
    text(title,M+40,y,14,"Medium")
    return para(info,M+40,y+21,C-40,11.4,16.3,limit=3)
def bodyrow(left,right,y,h):
    text(left,M,y,12.5,"Medium")
    used=para(right,M+154,y,C-154,11.3,16.25,limit=4)
    assert used<=y+h-6,(left,used-y)
    line(y+h)

header(1)
text("Vetra в строке меню",M,92,30,"Title")
c.drawImage(str(base/"cmd/vetra/assets/MenuLogo@2x.png"),M,H-151,20,18,mask="auto")
text("Нажмите логотип Vetra в верхней строке Mac, чтобы открыть меню.",M+28,136,12,"Body",grey)
# Typeset menu diagram. The appearance of native macOS menus depends on the system.
box(M,170,237,272,19,"#202229")
def menuword(value,y,size=11.6,color="#f7f7f9",weight="Medium",key=""):
    text(value,M+19,y,size,weight,color)
    if key:
        text(key,M+217,y,size,weight,color,"right")
def divider(y):
    c.setLineWidth(.55)
    c.setStrokeColor(HexColor("#464854"))
    c.line(M+14,H-y,M+223,H-y)
menuword("Vetra · Обход включён",184,10.4,"#c6c7d4")
menuword("Выключить обход",205)
menuword("General · YouTube ALT14",220,9.3,"#b6bac9","Body")
divider(239)
box(M+8,243,221,22,7,"#655bb0")
menuword("Проверить сервисы",248)
menuword("Доступно 10 из 10",267,key="›")
menuword("Подобрать профиль",283,key="›")
menuword("Проба YouTube на 90 секунд",299)
menuword("Telegram",315,key="›")
menuword("Twitch HD",331,key="›")
divider(348)
menuword("Открыть Vetra",354)
menuword("Настройки…",370)
menuword("Открывать при входе",386)
menuword("Проверить обновления…",402)
divider(417)
menuword("Выключить и выйти",422)
x=M+258
tw=C-258
text("Быстрый доступ",x,179,15,"Title")
para("Выберите «Включить обход». При первом запуске выберите режим DNS. Подтвердите запрос macOS. Основное окно можно закрыть.",x,205,tw,11.2,15.8,limit=5)
text("Что видно в меню",x,292,15,"Title")
para("Меню V открывается в текущем пространстве. Наведите указатель на «Доступно 10 из 10», чтобы узнать время ответа сервисов. «Открыть Vetra» покажет окно на рабочем столе.",x,318,tw,11.1,15.8,limit=6)
assert step(1,"Проверить подключение",
    "Выберите «Проверить сервисы». Когда проверка закончится, снова нажмите логотип Vetra. При выключенной Vetra проверяется прямое соединение.",459)<=525
assert step(2,"Найти другой профиль",
    "Выберите «Подобрать профиль → Начать подбор». Соединения могут ненадолго прерваться. Во время перебора доступна команда «Отменить подбор».",531)<=596
assert step(3,"Возвращаться в меню после перезагрузки",
    "Отметьте «Открывать при входе». После входа в систему нажмите значок Vetra, выберите «Включить обход» и подтвердите запрос macOS.",603)<=669
box(M,675,C,96,16,"#f1f0fa")
text("Если macOS не может проверить разработчика",M+15,687,12.1,"Medium",accent)
para("Подпись локальная. Apple не проверяла эту сборку. Если вы доверяете источнику, после попытки запуска откройте «Конфиденциальность и безопасность» в системных настройках и выберите «Всё равно открыть».",M+15,707,C-30,10.5,13.8,limit=3)
link="Инструкция Apple по открытию приложения"
length=text(link,M+15,751,10.2,"Medium",accent)
c.setStrokeColor(HexColor(accent))
c.setLineWidth(.5)
c.line(M+15,H-762,M+15+length,H-762)
c.linkURL("https://support.apple.com/ru-ru/guide/mac-help/mh40616/mac",(M+13,H-765,M+17+length,H-748),relative=0,thickness=0)
c.showPage()

header(2)
text("Установка и настройка",M,92,28,"Title")
text("Откройте DMG или распакуйте ZIP. Перетащите Vetra в «Программы».",M,135,11.8,"Body",grey)
box(M,169,C,87,16,"#20222c")
text("Учитывайте настройки других пользователей Mac",M+17,184,15,"Medium","#fafafe")
para("Завершите прежнюю Vetra и другие версии zapret. Общие правила DNS влияют на весь Mac. На рабочем компьютере выберите «Только системный DNS».",M+17,210,C-34,11.2,15.4,"#e0e1ec",limit=2)
text("Если пропал доступ",M,281,19,"Title")
bodyrow("Нет интернета","Строка «Интернет» показывает ответ контрольной страницы Apple. Проверьте Wi-Fi, вход в сеть и VPN. Без этого ответа подбор откладывается.",321,64)
bodyrow("Сбой на сайте","Сначала обновите страницу. Нажмите строку с ошибкой в Vetra. Для YouTube и Discord при повторном сбое возможен автоподбор. Для расширенного поиска нажмите «Подобрать».",400,64)
bodyrow("Видео YouTube","В меню V выберите «Проба YouTube на 90 секунд». Варианты «Поток 9–12» меняют и HTTP/3. VPS не нужен. Обновите вкладку, перемотайте ролик и сохраните удачный вариант.",479,64)
bodyrow("Свой домен","Откройте «Сайты» и добавьте домен в «Мои». Для участия в подборе отдельно включите проверку у его имени. Можно выбрать до трёх сайтов.",558,64)
text("Как вернуться к прежней настройке",M,647,18,"Title")
para("Отключите обход и прокси в Telegram. Для удаления выключите «Открывать при входе», сохраните нужные домены и выберите «Настройки → Удалить данные». Подтвердите сброс, нажмите «Выйти из Vetra» и перенесите приложение в корзину.",M,681,C,11.4,16.6,limit=3)
para("Для обращения за помощью откройте «Журнал» → «Отчёт для GitHub». Просмотрите текст до копирования. Не публикуйте личные адреса, данные для входа и полные журналы.",M,744,C,10.4,14.4,limit=2)
c.showPage()
header(3)
text("Twitch в 1080p и 1440p",M,92,28,"Title")
text("Оба режима по умолчанию выключены. Они требуют разрешения на изменение DNS.",M,135,11.7,"Body",grey)
box(M,169,C,94,16,"#20222c")
text("Логотип Vetra → Twitch HD",M+17,184,15,"Medium","#fafafe")
para("Для HD выберите «Включить через XBox DNS». Для 1440p откройте это меню ещё раз и выберите «Twitch 2K → Включить 2K». В окне Vetra обе настройки доступны в разделе «Стратегия». После изменения в окне нажмите «Сохранить».",M+17,210,C-34,11.1,15.2,"#e0e1ec",limit=3)
text("Что выбрать в плеере",M,286,18,"Title")
bodyrow("Качество","Войдите в Twitch и обновите вкладку с записью или эфиром. Нажмите шестерёнку → «Качество». Выберите 1440p60 или «Источник», если такой вариант доступен.",321,64)
bodyrow("Предел 720p","Проверьте системный DNS в браузере и статус Twitch HD в «Стратегии». Если сервис недоступен, Vetra вернёт обычный маршрут. Уже открытое соединение может сохраниться.",399,64)
bodyrow("Нет 1440p","Убедитесь, что 2K включён. Проверьте вход в Twitch, наличие источника 1440p и поддержку кодека. Закройте вкладки Twitch на минуту. Если нужно, перезапустите браузер.",477,64)
text("Какие данные видит XBox DNS",M,564,18,"Title")
bodyrow("Только HD","Через XBox DNS идёт соединение с usher.ttvnw.net для получения списка качеств. Провайдер временно хранит IP, домен, время и параметры соединения.",599,64)
bodyrow("HD и 2K","Добавляется весь API на gql.twitch.tv для приложений с системным DNS. Содержимое шифруется TLS. Vetra не читает токены браузера. Видео идёт напрямую.",677,64)
para("В меню Twitch HD выберите «Выключить 2K, оставить HD» для возврата к прямому API. Команда «Выключить HD и 2K» отключает оба маршрута.",M,753,C,10.2,13.4,limit=2)
c.showPage()

header(4)
text("Roblox и приватность",M,92,28,"Title")
text("Режим «Только системный DNS» отключает внешние маршруты для игр и видео.",M,135,12,"Body",grey)
box(M,169,C,94,16,"#20222c")
text("Если в Roblox пропали превью",M+17,184,15,"Medium","#fafafe")
para("Включите «Roblox, Twitch и Kick напрямую». Сохраните изменения и заново откройте игру. В меню Vetra нажмите «Проверить сервисы». Проверьте строки «Запуск Roblox» и «Превью плейсов» до включения внешнего DNS.",M+17,210,C-34,11.1,15.2,"#e0e1ec",limit=3)
text("Запросы к сервисам",M,286,18,"Title")
bodyrow("Резерв для превью","По умолчанию Vetra использует DNS текущей сети. При сбое она проверяет второй адрес Roblox и загружает маленькую публичную картинку или проверяет сертификат.",321,64)
bodyrow("Внешний DNS","Выключен по умолчанию. С вашего согласия при сбое обоих адресов Roblox Vetra запросит tr.rbxcdn.com у Quad9 или Cloudflare. Эти службы увидят IP и имя сервера.",399,64)
bodyrow("Проверки в фоне","Для автоподбора Vetra проверяет семь узлов и выбранные вами сайты. Команда «Проверить сервисы» добавляет Roblox и Twitch. Фоновые проверки можно выключить.",477,64)
text("Что остаётся на Mac",M,564,18,"Title")
bodyrow("Сеанс Vetra","Профили и настройки хранятся на Mac. Служба принимает команды только от запущенной панели Vetra. При выключении обхода временные правила DNS снимаются.",599,64)
bodyrow("DNS браузера","Если вы выбрали системный DNS, он действует на все сайты в браузере и после выхода из Vetra. В сети без шифрования DNS провайдер может видеть запрошенные домены.",677,64)
para("Для возврата к прежнему DNS откройте настройки безопасности браузера, выберите прежний сервер и перезапустите браузер. Отдельный DNS может помешать работе Twitch HD и 2K.",M,753,C,10.2,13.4,limit=2)
c.showPage()
header(5)
text("Telegram без VPS",M,92,28,"Title")
text("Для локального прокси достаточно Vetra и приложения Telegram на этом Mac.",M,135,11.4,"Body",grey)
c.drawImage(str(assets/"telegram-local.png"),M,H-165-214,291,214,preserveAspectRatio=True)
x=M+309
text("Локальный MTProto",x,173,15,"Title")
para("Vetra принимает соединения только на этом Mac. Запускать общий обход и вводить пароль администратора не нужно.",x,199,C-309,11.1,15.8,limit=5)
text("Какие данные видны",x,292,15,"Title")
para("Telegram видит ваш IP. Секрет хранится на этом Mac. Не передавайте ссылку и секрет другим людям.",x,318,C-309,10.6,14.6,limit=5)
assert step(1,"Выберите V → Telegram → Включить без VPS",
    "При первом запуске Vetra подберёт свободный порт и создаст секрет. Если оставить прокси включённым, он запустится вместе с Vetra.",411)<=483
assert step(2,"Нажмите «Добавить в Telegram»",
    "Подтвердите подключение в Telegram. Для ручной настройки откройте «Параметры MTProto» и введите в клиенте адрес, порт и секрет.",493)<=565
assert step(3,"Проверьте сообщения и фотографии",
    "Надпись «Прокси готов» означает, что порт открыт. После ответа сервера появится «Telegram ответил». Доступ к отдельным файлам зависит от сети.",575)<=647
box(M,661,C,110,16,"#f1f0fa")
text("Как отключить или перенастроить прокси",M+15,675,12.6,"Medium",accent)
para("В меню V → Telegram нажмите «Выключить локальный прокси». Выберите другое подключение и в Telegram. Чтобы заменить порт и секрет, нажмите «Сбросить» в режиме «Без VPS». Затем включите прокси снова и добавьте его в Telegram. Параметры вашего VPS сохранятся.",M+15,699,C-30,10.7,14.4,limit=5)
c.showPage()
header(6)
text("Telegram через свой VPS",M,92,28,"Title")
text("Нужен сервер с SSH и пересылкой TCP. Основной обход можно оставить выключенным.",M,135,11.4,"Body",grey)
# The screenshot comes from the clean, offline UI fixture.
c.drawImage(str(assets/"telegram.png"),M,H-165-214,291,214,preserveAspectRatio=True)
x=M+309
text("Что понадобится",x,173,15,"Title")
para("Адрес VPS, порт SSH и логин на сервере. Спросите у хостинга отпечаток ключа сервера или проверьте его из консоли VPS.",x,199,C-309,11.1,15.8,limit=6)
text("Что увидит VPS",x,293,15,"Title")
para("Внешний IP, адреса серверов, время и объём передачи. Режим охватывает TCP в сетях Telegram. UDP-звонки и браузер в него не входят.",x,319,C-309,10.6,14.6,limit=5)
assert step(1,"В Vetra выберите Telegram → Свой VPS",
    "Укажите адрес, порт SSH и пользователя. Порт на Mac по умолчанию 17890. Выберите пароль, файл ключа или SSH-агент и нажмите «Подключить».",414)<=486
assert step(2,"Сверьте отпечаток ключа сервера",
    "При расхождении с данными хостинга отмените вход. Пароль или кодовую фразу вводите в окне Vetra. Не вводите пароль SSH в Telegram.",496)<=568
assert step(3,"Нажмите «Добавить в Telegram»",
    "Подтвердите подключение в Telegram. Откройте чат и проверьте загрузку фото. Если клиент не открылся, введите в нём данные из окна «Параметры SOCKS5».",578)<=650
box(M,667,C,104,16,"#f1f0fa")
text("Как запомнить пароль и восстановить прокси",M+15,680,12.6,"Medium",accent)
para("В окне входа отметьте «Запомнить пароль в Связке ключей». При запуске Vetra восстановит прокси, если он работал перед выходом. Чтобы оставить его выключенным, выберите V → Telegram → «Отключить прокси». Удалить пароль можно на вкладке Telegram.",M+15,704,C-30,10.7,14.4,limit=4)
c.showPage()
header(7)
text("Обновления из Vetra",M,92,28,"Title")
text("Обновляйте Vetra через меню V или настройки. Вход в GitHub не нужен.",M,135,11.4,"Body",grey)
c.drawImage(str(assets/"updates.png"),M,H-165-214,291,214,preserveAspectRatio=True)
x=M+309
text("Проверить сейчас",x,173,15,"Title")
para("Нажмите «Проверить обновления». Для проверки доступной версии Vetra обращается к GitHub. Основной обход можно оставить выключенным.",x,199,C-309,10.7,15.2,limit=6)
text("Проверять в фоне",x,293,15,"Title")
para("Включите «Обновления в фоне». Пока Vetra запущена, она проверяет версию раз в сутки. Скачивание начинается только по кнопке.",x,319,C-309,10.6,14.6,limit=5)
assert step(1,"Скачайте новую версию",
    "Если обновление доступно, рядом с настройками появится точка. Нажмите «Скачать». Vetra проверит размер, контрольную сумму и подпись пакета.",410)<=482
assert step(2,"Выберите время перезапуска",
    "Нажмите «Установить и перезапустить», когда можно прервать соединения. Если нажать «Позже», пакет останется в памяти до выхода из Vetra.",492)<=564
assert step(3,"Вернитесь к работе",
    "Если используете общий обход, включите его и подтвердите запрос macOS. Проверьте выбранный прокси в Telegram. Связка ключей нужна только для сохранённого пароля VPS.",574)<=646
box(M,661,C,110,16,"#f1f0fa")
text("Переход с ранних версий",M+15,674,12.6,"Medium",accent)
para("Если у вас версия до 1.11.0, один раз установите публичную сборку из lemmabaker/Vetra. Завершите Vetra через меню V и замените приложение в той же папке. Для следующих обновлений достаточно кнопки в приложении. Если GitHub временно недоступен, повторите проверку позже.",M+15,697,C-30,10.65,14.5,limit=5)
c.showPage()
c.save()
print(out)
