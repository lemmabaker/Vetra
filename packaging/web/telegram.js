'use strict';
// SSH credentials, key paths, fingerprints, the MTProto secret and the SOCKS
// password never enter this page. Native actions own both dialogs and links.
const tgHints={
  password:'В окне входа можно сохранить пароль в Связке ключей на этом Mac.',
  key:'После проверки VPS выберите закрытый ключ SSH на этом Mac. Файл останется у вас.',
  agent:'Vetra запросит подпись у SSH-агента на Mac. Сервер не получит доступ к агенту.'
};
let tgMethod='password',tgLoaded='',tgPrevious='';
let tgMode='';
function tgSSHRunning(){return ['connecting','online','retrying'].includes(frame?.telegram?.phase)}
function telegramRunning(){return tgSSHRunning()||frame?.localTelegram?.phase==='online'}
function tgSelectMode(mode){
  tgMode=mode;
  $('tgForm').scrollTop=0;
  renderTelegram(frame.telegram||{},!!frame.busy);
}
function tgRead(){
  return {host:$('tgHost').value.trim(),port:Number($('tgPort').value),user:$('tgUser').value.trim(),
    method:tgMethod,localPort:Number($('tgLocal').value)};
}
function tgFieldError(id,message){
  for(const el of all('#tgForm input'))el.removeAttribute('aria-invalid');
  $('tgError').hidden=!message;
  $('tgError').textContent=message||'';
  if(id){$(id).setAttribute('aria-invalid','true');$(id).focus()}
}
function tgChoose(method){
  tgMethod=method;
  for(const button of all('[data-auth]'))button.setAttribute('aria-pressed',String(method===button.dataset.auth));
  tgHint(frame?.telegram||{},!!frame?.busy);
}
function tgSameLogin(saved,cfg){
  return saved&&saved.method===cfg.method&&saved.user===cfg.user&&saved.port===cfg.port&&
    saved.host===cfg.host.toLowerCase().replace(/^\[|\]$/g,'');
}
function tgHint(t,busy){
  const active=t.phase==='online'||t.phase==='retrying';
  const remembered=t.remembered&&tgSameLogin(t.server,tgRead());
  const hint=remembered
    ?(active?'При запуске Vetra восстановит прокси.':'Пароль сохранён в Связке ключей.')
    :(active?'После остановки прокси выключите его и в настройках Telegram.':tgHints[tgMethod]);
  if($('tgHintText').textContent!==hint)$('tgHintText').textContent=hint;
  $('tgForgetPassword').hidden=!remembered;
  $('tgForgetPassword').disabled=busy||t.phase==='connecting';
}
function tgSubmit(e){
  e.preventDefault();
  if(tgMode!=='vps'||frame.busy||tgSSHRunning())return;
  const cfg=tgRead();
  const validPort=(name,min)=>/^\d{1,5}$/.test($(name).value)&&Number($(name).value)>=min&&Number($(name).value)<=65535;
  const host=cfg.host.toLowerCase();
  const validHost=host.includes(':')?/^[\da-f:.]+$|^\[[\da-f:.]+\]$/.test(host):
    host.includes('.')&&host.length<=253&&!host.endsWith('.localhost')&&
    host.split('.').every(part=>/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(part));
  if(!validHost)
    return tgFieldError('tgHost','Укажите IP или доменное имя без протокола и порта.');
  if(!validPort('tgPort',1))return tgFieldError('tgPort','Порт SSH должен быть от 1 до 65535.');
  if(!/^[a-z0-9_][a-z0-9_.-]{0,62}$/i.test(cfg.user))
    return tgFieldError('tgUser','Укажите имя пользователя SSH на сервере.');
  if(!validPort('tgLocal',1024))return tgFieldError('tgLocal','Порт на Mac должен быть от 1024 до 65535.');
  if(frame.localTelegram?.saved&&cfg.localPort===frame.localTelegram.port)
    return tgFieldError('tgLocal','Этот порт уже занят локальным прокси MTProto.');
  tgFieldError();
  const connect=()=>post('telegram-start',{telegram:cfg});
  const old=frame.telegram?.server;
  const same=tgSameLogin(old,cfg);
  const replace=old&&(old.host!==cfg.host.toLowerCase().replace(/^\[|\]$/g,'')||old.port!==cfg.port||old.user!==cfg.user||old.localPort!==cfg.localPort);
  const remove=frame.telegram?.remembered&&!same;
  if(replace||remove){
    const changes=remove?' После подключения Vetra удалит прежний пароль SSH из Связки ключей.':'';
    const client=replace?' Добавьте прокси в Telegram заново и удалите прежнее подключение.':'';
    modal('Заменить параметры прокси?','Vetra сохранит изменения после успешной проверки.'+changes+client,'Подключить',connect);
  }else connect();
}
function initTelegram(){
  $('tgModeLocal').onclick=()=>tgSelectMode('local');
  $('tgModeVPS').onclick=()=>tgSelectMode('vps');
  $('tgLocalStart').onclick=()=>post('telegram-local-start');
  $('tgLocalStop').onclick=()=>post('telegram-local-stop');
  $('tgLocalForget').onclick=()=>modal('Сбросить локальный прокси?',
    'Vetra удалит порт и секрет MTProto с этого Mac. При следующем включении добавьте новый прокси в Telegram. Настройки VPS сохранятся.',
    'Сбросить',()=>post('telegram-local-forget'));
  $('tgForm').onsubmit=tgSubmit;
  $('tgForm').oninput=()=>{tgFieldError();tgHint(frame.telegram||{},!!frame.busy)};
  for(const b of all('[data-auth]'))b.onclick=()=>tgChoose(b.dataset.auth);
  $('tgStop').onclick=()=>post('telegram-stop');
  $('tgOpen').onclick=()=>post(tgMode==='local'?'telegram-local-open':'telegram-open');
  $('tgManual').onclick=()=>post(tgMode==='local'?'telegram-local-details':'telegram-details');
  $('tgForgetPassword').onclick=()=>modal('Забыть пароль SSH?',
    'Vetra удалит пароль из Связки ключей и отключит прокси. Адрес VPS, ключ сервера и настройки Telegram сохранятся. При следующем подключении введите пароль заново.',
    'Забыть пароль',()=>post('telegram-forget-password'));
  $('tgForget').onclick=()=>modal('Забыть VPS на этом Mac?',
    'Vetra удалит параметры VPS, сохранённый пароль SSH из Связки ключей и локальный пароль прокси. Запись в Telegram удалите отдельно. Файлы ключей останутся на Mac.',
    'Забыть',()=>post('telegram-forget'));
  $('tgHelp').onclick=()=>tgMode==='local'?modal('Как подключить без VPS',
    'Включите локальный прокси, нажмите «Добавить в Telegram» и подтвердите подключение в приложении Telegram. Повторять настройку при каждом запуске не нужно.\n\nVetra принимает соединения только на этом Mac. Сначала она пробует WebSocket с проверкой сертификата, затем прямое подключение MTProto к Telegram. Сервис видит ваш IP. Возможны ограничения отдельных файлов и звонков.\n\nПри смене прокси выберите нужный вариант в Telegram. Если выключите прокси в Vetra, выключите его и в клиенте.'):modal('Как подключить Telegram',
    'Используйте доверенный VPS с SSH и разрешённой пересылкой TCP. Лучше завести отдельного пользователя без прав администратора. Первый отпечаток ключа сверьте в консоли хостинга.\n\nВ окне входа можно сохранить пароль SSH в Связке ключей. Тогда Vetra при запуске восстановит включённый прокси. Чтобы оставить его выключенным, отключите прокси перед выходом.\n\nЧерез VPS идут TCP-соединения к серверам Telegram. Оператор VPS видит IP, время и объём передачи. Звонки по UDP и браузер не входят в этот режим.\n\nПосле отключения прокси выключите его и в настройках Telegram.');
}
function renderTelegram(t,busy){
  const local=frame.localTelegram||{phase:'off'},running=local.phase==='online';
  const phase=t.phase||'off',active=tgSSHRunning(),online=phase==='online';
  if(!tgMode)tgMode=running||local.saved||!t.server?'local':'vps';
  const selected=tgMode==='local';
  $('tgModeLocal').setAttribute('aria-pressed',String(selected));
  $('tgModeVPS').setAttribute('aria-pressed',String(!selected));
  $('tgModeLocal').dataset.on=String(running);
  $('tgModeVPS').dataset.on=String(online);
  $('tgLocalPane').hidden=!selected;$('tgVPSPane').hidden=selected;
  $('tgTab').dataset.online=String(online||running);
  $('tgLocalPort').textContent=local.port?String(local.port):'Автоматически';
  $('tgLocalStart').hidden=running;$('tgLocalStart').disabled=running||busy;
  $('tgLocalStop').hidden=!running;$('tgLocalStop').disabled=!running||busy;
  $('tgLocalForget').hidden=running||!local.saved;$('tgLocalForget').disabled=busy||running;
  const marker=JSON.stringify(t.server||null);
  // The menu can reconnect a saved profile while a different draft is visible.
  if(marker!==tgLoaded||(online&&t.server&&JSON.stringify(tgRead())!==marker)){
    const c=t.server||{host:'',port:22,user:'',method:'password',localPort:17890};
    $('tgHost').value=c.host;$('tgPort').value=String(c.port);
    $('tgUser').value=c.user;$('tgLocal').value=String(c.localPort);
    tgChoose(c.method);tgFieldError();tgLoaded=marker;
  }
  tgHint(t,busy);
  $('tgStatus').dataset.phase=selected?(local.reason?'failed':local.partial?'partial':local.phase):phase;
  for(const el of all('#tgForm input,#tgForm [data-auth]'))el.disabled=busy||active;
  $('tgConnect').hidden=active;$('tgConnect').disabled=busy||active;
  $('tgConnect').querySelector('span').textContent=phase==='failed'?'Повторить':'Подключить';
  $('tgStop').hidden=!active;$('tgStop').disabled=busy||!active;
  $('tgStop').querySelector('span').textContent=phase==='connecting'?'Отменить':'Отключить';
  $('tgForget').hidden=!t.server||active;$('tgForget').disabled=busy;
  const available=selected?running:online;
  $('tgOpen').disabled=!available||busy;
  $('tgManual').textContent=selected?'Параметры MTProto':'Параметры SOCKS5';
  $('tgManual').hidden=!available;$('tgManual').disabled=!available||busy;
  $('tgScope').hidden=available;
  const content=selected?localTelegramContent(local):{
    off:['Прокси выключен','Telegram через VPS','Подключитесь к серверу, затем добавьте прокси в Telegram. Остальной трафик не изменится.'],
    connecting:['Подключение','Проверяем VPS','При первом входе сверьте отпечаток ключа SSH. Затем Vetra проверит доступ к Telegram через ваш сервер.'],
    retrying:['Связь прервана','Восстанавливаем связь','Vetra повторит подключение к вашему VPS. Локальный прокси пока недоступен.'],
    failed:['Нет подключения','Проверьте настройки',t.reason||'Не удалось подключиться к серверу. Проверьте параметры VPS и повторите попытку.'],
    online:t.used?['Прокси работает','Соединение установлено','Vetra приняла подключение к серверам Telegram. Можно закрыть это окно. Прокси останется в строке меню.']:
      ['Прокси готов','Откройте Telegram','Нажмите «Добавить в Telegram» и подтвердите подключение в клиенте. Для ручной настройки откройте параметры SOCKS5.']
  }[phase];
  if(content){
    const key=content.join('|');
    if(key!==tgPrevious){
      [$('tgState').textContent,$('tgTitle').textContent,$('tgDescription').textContent]=content;
      tgPrevious=key;
    }
  }
}


function localTelegramContent(local){
  if(local.phase==='failed')return ['Ошибка запуска','Порт недоступен',local.reason||'Перезапустите локальный прокси.'];
  if(local.phase!=='online')return ['Прокси выключен','Telegram на Mac',
    'Включите прокси, затем добавьте его в Telegram. Общий обход можно оставить выключенным.'];
  if(local.reason)return ['Нет ответа','Проверьте связь',local.reason];
  if(local.partial)return ['Есть ограничения','Частичный доступ',
    'Telegram отвечает, но отдельные серверы недоступны. Некоторые фото и видео могут не открыться.'];
  if(!local.used)return ['Прокси готов','Откройте Telegram',
    'Нажмите «Добавить в Telegram» и подтвердите подключение. Если прокси уже добавлен, выберите его в Telegram.'];
  const transport=local.transport==='wss'?'WebSocket':'TCP';
  return ['Telegram ответил · '+transport,'Связь установлена',
    'Можно закрыть окно. Прокси останется в строке меню, пока работает Vetra.'];
}
