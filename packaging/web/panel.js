'use strict';
const $=id=>document.getElementById(id);
const all=s=>[...document.querySelectorAll(s)];
const nameOf=id=>frame?.profiles?.find(p=>p.id===id)?.name||'General';
const element=(tag,cls,content)=>{
  const n=document.createElement(tag);if(cls)n.className=cls;
  if(content!==undefined)n.textContent=content;return n;
};
const symbol=key=>{const el=element('i');icon(el,key);return el};
const plainBtn=(label,cls)=>{const b=element('button',cls||'plain',label);b.type='button';return b};
const clone=x=>JSON.parse(JSON.stringify(x));
const timeOf=ms=>new Date(ms).toLocaleTimeString('ru-RU',{hour:'2-digit',minute:'2-digit',second:'2-digit'});
const themeQuery=matchMedia('(prefers-color-scheme: light)');
const endpointInfo=[
  ['youtube','YouTube','youtube','www.youtube.com','Ответ 204 на запрос страницы проверки YouTube.'],
  ['image','Превью','image','i.ytimg.com','Загрузка миниатюры в формате JPEG.'],
  ['video','Googlevideo','video','redirector.googlevideo.com','Запрос к служебному адресу Googlevideo. Он не загружает ролик и не проверяет перемотку.'],
  ['discord','Discord','discord','discord.com','Проверка адреса шлюза Discord в ответе API. Голосовой звонок проверяется отдельно в Discord.'],
  ['gateway','Шлюз Discord','gateway','gateway.discord.gg','Устанавливаю соединение WebSocket и жду приветствие Discord. Вход в аккаунт не выполняется.'],
  ['media','Файлы Discord','media','cdn.discordapp.com','Загрузка изображения с сервера файлов Discord.'],
  ['roblox','Запуск Roblox','game','clientsettingscdn.roblox.com','Vetra скачивает и читает настройки загрузчика Roblox для Mac. Вход в аккаунт и присоединение к игре не проверяются.'],
  ['places','Превью плейсов','places','thumbnails.roblox.com · tr.rbxcdn.com','Vetra запрашивает значок публичного плейса и проверяет, что изображение PNG 150 × 150 загрузилось целиком.'],
  ['twitch','Серверы Twitch','live','usher.ttvnw.net · static-cdn.jtvnw.net','Проверка защищённого соединения с сервером плейлистов и загрузки изображения с CDN Twitch. Эфиры и записи проверяйте в плеере. Если 1440p недоступно, в меню «Качество» Twitch указывает причину.'],
  ['control','Интернет','globe','www.apple.com','Контрольная страница Apple. Если она недоступна, Vetra откладывает подбор профиля.']
];
let shownChecks=endpointInfo,watchKey=null;
const issues={dns:'Ошибка DNS',timeout:'Тайм-аут',tls:'Ошибка TLS',certificate:'Сертификат',content:'Другой ответ',network:'Нет связи',cancelled:'Отменено'};
let frame=null, page='home', tab='include', draft=null, activePick=null, siteKey='', logKey='', noticeTimer=0, focusReturn=null;
let operation='',siteAction='',lastButton=null;
const state=()=>frame?.state;
const dark=()=>document.documentElement.dataset.theme==='dark';
function post(op,extra={}){
  const host=window.webkit?.messageHandlers?.vetra;
  if(!host){toast('Управление доступно в приложении Vetra.');return false}
  if(operation&&op!=='ready'&&op!=='status'&&op!=='quit')return false;
  if(!op.startsWith('update-')&&!['ready','status','quit','settings'].includes(op))operation=op;
  host.postMessage(JSON.stringify({op,...extra}));
  return true;
}
function toast(message){
  clearTimeout(noticeTimer);
  $('toast').textContent=message;$('toast').hidden=false;
  noticeTimer=setTimeout(()=>$('toast').hidden=true,3400);
}
function modal(title,message,action,accept){
  const d=$('dialog');
  $('dialogText').dataset.report='false';$('dialogTitle').textContent=title;$('dialogText').textContent=message;
  const buttons=$('dialogButtons');buttons.replaceChildren();
  if(action){
    const no=plainBtn('Отмена','button outline'),yes=plainBtn(action,'button filled');
    no.onclick=()=>d.close();yes.onclick=()=>{d.close();accept()};
    buttons.append(no,yes);
  }
  if(!d.open){focusReturn=document.activeElement;d.showModal()}
  d.scrollTop=0;
  (buttons.firstElementChild||$('closeDialog')).focus();
}
$('closeDialog').onclick=()=>$('dialog').close();
$('dialog').addEventListener('close',e=>{
  // The close event can arrive after the next control already took focus.
  if(e.target.open)return;
  if(document.activeElement===document.body||e.target.contains(document.activeElement))
    focusReturn?.focus({preventScroll:true});
  focusReturn=null;
});
$('dialog').addEventListener('click',e=>{
  if(e.target!==$('dialog'))return;
  const r=e.target.getBoundingClientRect();
  if(e.clientX<r.left||e.clientX>r.right||e.clientY<r.top||e.clientY>r.bottom)e.target.close();
});
document.addEventListener('dragover',e=>{if(e.target!==$('domain'))e.preventDefault()});
document.addEventListener('drop',e=>{if(e.target!==$('domain'))e.preventDefault()});
function applyTheme(){
  const wanted=frame?.theme||'system';
  const theme=wanted==='system'?(themeQuery.matches?'light':'dark'):wanted;
  document.documentElement.dataset.theme=theme;
  icon($('theme'),theme==='dark'?'sun':'moon');
  $('theme').setAttribute('aria-label',theme==='dark'?'Включить светлую тему':'Включить тёмную тему');
  all('[data-theme-choice]').forEach(n=>n.setAttribute('aria-pressed',String(n.dataset.themeChoice===wanted)));
}
themeQuery.addEventListener('change',()=>{applyTheme();syncRibbon()});
$('theme').onclick=()=>post('theme',{value:dark()?'light':'dark'});
all('[data-theme-choice]').forEach(n=>n.onclick=()=>post('theme',{value:n.dataset.themeChoice}));
// The Kick switch belongs to the native menu. It is never a pending panel edit.
function planKey(cfg){return JSON.stringify(cfg,(key,value)=>key==='disableKick'?undefined:value)}
function dirty(){return draft&&planKey(draft)!==planKey(state()?.config)}
function openPage(target,force=false){
  if(!frame||!['home','strategy','sites','log','settings','telegram'].includes(target))return;
  if(!force&&page==='strategy'&&dirty()&&target!==page){
    modal('Выйти без сохранения?','Выбранные параметры останутся без изменений.','Выйти',()=>openPage(target,true));return;
  }
  closeOptions(false);
  clearTimeout(noticeTimer);$('toast').hidden=true;
  page=target;
  all('main>.page').forEach(n=>n.hidden=n.id!==target);
  all('header [data-open]').forEach(n=>{
    if(n.dataset.open===target)n.setAttribute('aria-current','page');else n.removeAttribute('aria-current');
  });
  const scroller=$(target).querySelector('.scroller');
  if(scroller)scroller.scrollTop=0;
  draft=target==='strategy'?clone(state().config):null;
  if(target==='sites'){setList(tab);siteKey=''}
  render();
}
all('[data-open]').forEach(n=>n.addEventListener('click',()=>openPage(n.dataset.open)));
function activeHint(s){
  if(s.dnsIssue)return s.dnsIssue;
  const checks=s.report?.checks||[];
  if(checks.some(x=>!x.ok&&!x.ignored))return 'Есть ошибки. Нажмите на сервис, чтобы узнать причину.';
  if(s.stage==='check'&&!checks.length)return 'Проверяю доступность сервисов…';
  if(s.config.twitch2K&&(s.twitchRoute==='fallback'||s.twitchAPIRoute==='fallback'))
    return 'Twitch 2K временно недоступен. Проверьте «Стратегию».';
  if(frame.kickModule&&s.kickRoute==='busy')return 'Порт 443 занят. Kick работает без Nym.';
  if(frame.kickModule&&s.kickRoute==='armed'){
    const twitch=s.config.twitch2K?'Twitch 2K. ':s.config.twitchHD?'Twitch HD. ':'';
    return twitch+'Для сайта и API Kick включён маршрут через Nym.';
  }
  if(s.config.twitch2K)return 'Twitch 2K включён. Видео идёт напрямую.';
  if(s.config.twitchHD)return 'Twitch HD включён. Видео и чат идут напрямую.';
  return 'Трафик идёт напрямую с этого Mac.';
}
function phaseCopy(s){
  if(frame.busy==='enable')return ['Включение',s.installed?'Проверяю сетевой интерфейс…':'Подтвердите запуск службы в системном окне macOS.','starting'];
  if(frame.busy==='stop'||s.phase==='stopping')return ['Выключение','Снимаю сетевые правила…','stopping'];
  if(frame.repair)return ['Нет связи',s.reason||'Нужно обновить фоновую службу.','failed'];
  if(s.phase==='paused')return ['Пауза',s.reason,'paused'];
  if(s.phase==='failed')return [s.enabled?'Сбой запуска':'Сбой остановки',s.reason,'failed'];
  if(s.phase==='starting')return ['Включение','Запускаю локальное ядро…','starting'];
  if(s.phase==='active'){
    if(s.stage==='preview')return ['Проба YouTube','Обновите ролик и попробуйте перемотку. Если видео идёт, нажмите «Оставить».','active'];
    if(frame.busy==='try-video')return ['Проба YouTube','Переключаю профиль видеосерверов…','starting'];
    if(['scan','confirm'].includes(s.stage))return ['Идёт подбор',s.stage==='confirm'?'Проверяю результат ещё раз.':'Проверяю вариант '+s.attempt+' из '+s.total+'. Можно отменить в любой момент.','scan'];
    return ['Обход включён',activeHint(s),'active'];
  }
  return ['Обход выключен',s.installed?'Сайты открываются напрямую, без обработки трафика.':'macOS запросит разрешение администратора на этот сеанс.','off'];
}
let panelShown=true,clockTimer=0;
const homeVisible=()=>panelShown&&!document.hidden&&page==='home';
function syncRibbon(){
  ribbon($('hero').dataset.phase,document.documentElement.dataset.theme,homeVisible());
}
function syncDisplay(){syncRibbon();updateClock()}
window.vetraVisibility=shown=>{if(panelShown!==shown){panelShown=shown;syncDisplay()}};
document.addEventListener('visibilitychange',syncDisplay);
function updateClock(){
  const s=state(),el=$('duration');
  el.hidden=!s?.since||s.phase!=='active'||page!=='home';
  if(el.hidden||!homeVisible()){
    if(clockTimer)clearInterval(clockTimer);
    clockTimer=0;
    return;
  }
  if(!clockTimer)clockTimer=setInterval(updateClock,1000);
  if(s.stage==='preview'){
    const left=Math.max(0,Math.ceil((s.trialUntil-Date.now())/1000));
    $('trialClock').textContent=left?'Верну прежний профиль через '+Math.floor(left/60)+':'+String(left%60).padStart(2,'0'):'Возвращаю прежний профиль…';
    $('keepTrial').disabled=!!frame.busy||!left;
    $('nextTrial').disabled=!!frame.busy||!left;
  }
  const sec=Math.max(0,Math.floor((Date.now()-s.since)/1000));
  el.textContent=[Math.floor(sec/3600),Math.floor(sec/60)%60,sec%60].map(n=>String(n).padStart(2,'0')).join(':');
}
function buildChecks(sites=[]){
  const next=JSON.stringify(sites);if(watchKey===next)return;
  watchKey=next;
  const extra=sites.map(host=>['site:'+host,host,'globe',host,'Проверяю защищённое соединение с этим сайтом по IPv4. Ответ TLS подтверждает доступ к серверу. Страницы и содержимое сайта не запрашиваются.']);
  shownChecks=[...extra,...endpointInfo];
  $('checks').replaceChildren();$('checks').classList.toggle('has-sites',!!sites.length);
  $('checks').scrollTop=0;
  for(const [key,title,kind] of shownChecks){
    const row=plainBtn('','result');row.id='result-'+key;
    const endpoint=element('span','endpoint'),badge=element('i','badge');icon(badge,kind);
    endpoint.append(badge,element('span','',title));
    const metric=element('span','measurement');
    metric.append(element('span','value','—'),element('span','indicator'));
    row.append(endpoint,metric);
    row.onclick=()=>checkDetail(key);
    $('checks').append(row);
  }
}
buildChecks();
function checkScroll(){
  const list=$('checks');
  list.classList.toggle('more-above',list.scrollTop>1);
  list.classList.toggle('more-below',list.scrollTop+list.clientHeight+1<list.scrollHeight);
}
$('checks').addEventListener('scroll',checkScroll,{passive:true});
new ResizeObserver(checkScroll).observe($('checks'));
function checkValue(c){
  if(!c)return '—';
  if(c.ignored)return c.issue==='private'?'Пропущен':'Исключён';
  if(c.ok)return c.ms+' мс';
  if(c.issue==='http')return 'HTTP '+c.code;
  return issues[c.issue]||'Нет ответа';
}
function videoStatus(s){
  if(s.config.disableYouTubeDNS)return 'Проверка видеосерверов YouTube выключена.';
  if(s.phase!=='active')return 'Для проверки узлов включите обход и запустите видео.';
  if(s.youtubeRoute==='video-partial')return 'Часть видеосерверов YouTube не отвечает. Одни ролики могут идти, а другие зависать. Запустите пробу YouTube на 90 секунд.';
  if(s.youtubeRoute==='video-ready')return 'Есть защищённое соединение с видеосервером YouTube. Воспроизведение проверьте в плеере.';
  if(s.youtubeRoute==='video-unknown')return 'Видеосервер не ответил. Vetra сохранила адрес из DNS вашей сети для повторной попытки.';
  return 'Пока нет свежей проверки видеосервера. Откройте ролик с системным DNS.';
}
function hdStatus(s){
  if(!s.config.twitchHD)return 'Twitch HD выключен.';
  if(s.phase!=='active')return 'Twitch HD включится вместе с обходом.';
  if(s.twitchRoute==='hd')return 'Сервер списка качеств доступен через XBox DNS.';
  if(s.twitchRoute==='fallback')return 'XBox DNS недоступен. Vetra вернула обычный маршрут.';
  return 'Twitch HD ждёт запроса списка качеств.';
}
function apiStatus(s){
  if(!s.config.twitch2K)return '';
  if(s.phase!=='active')return '2K включится вместе с обходом. Весь API gql.twitch.tv пойдёт через XBox DNS.';
  if(s.twitchAPIRoute==='fallback')return 'API Twitch снова идёт напрямую. 2K может быть недоступно.';
  if(s.twitchAPIRoute==='hd')return 'Весь API gql.twitch.tv доступен через XBox DNS. Для 1440p войдите в Twitch.';
  return 'Ожидание запроса к gql.twitch.tv. Обновите страницу записи или эфира.';
}
function checkDetail(key){
  if(!frame)return;
  const [,title,,host,explanation]=shownChecks.find(x=>x[0]===key);
  const c=state().report?.checks?.find(x=>x.id===key);
  let last=['twitch','roblox','places'].includes(key)?'Нажмите «Проверить» на обзоре. Фоновые проверки этот сервис пропускают.':'В последнем отчёте нет замера.';
  if(c){
    last=c.ignored?(c.issue==='private'?'Нет публичного IPv4-адреса. Соединение пропущено.':'Домен находится в исключениях.'):(c.ok?'Доступен · ':'Ошибка · ')+checkValue(c);
    if(c.ok)last+=c.code?' · HTTP '+c.code:' · TLS';
    const extra=['places','roblox','twitch'].includes(key),plan=state().report.plan,wasVideo=['image','video','youtube'].includes(key);
    last+='\n'+timeOf(state().report.time)+(state().report.direct?' · напрямую':extra?' · при включённой Vetra':' · '+nameOf(wasVideo&&plan?.video||plan?.main));
  }
  modal(title,(title===host?'':host+'\n')+last+'\n\n'+explanation+(key==='video'?'\n\n'+videoStatus(state()):'')+(key==='twitch'?'\n\n'+[hdStatus(state()),apiStatus(state())].filter(Boolean).join('\n'):''));
}
function renderChecks(s,busy,scanning){
  buildChecks(s.config.watch||[]);
  const checking=frame.busy==='check'||s.stage==='check'||scanning;
  const list=s.report?.checks||[];
  $('probe').disabled=busy||Boolean(s.stage)||frame.repair||s.enabled&&s.phase!=='active';
  $('probe').dataset.busy=String(checking);
  $('probe').setAttribute('aria-label',checking?'Идёт проверка':'Проверить сервисы');
  for(const [key,title] of shownChecks){
    const el=$('result-'+key),c=list.find(o=>o.id===key);
    const optional=!c&&list.length&&['roblox','places','twitch'].includes(key);
    const value=checking&&!c?'…':optional?'Вручную':checkValue(c);
    el.querySelector('.value').textContent=value;
    el.setAttribute('aria-label',title+', '+(c?value:checking?'проверяется':optional?'по кнопке Проверить':'нет замера'));
    el.dataset.result=checking?'busy':!c||c.ignored?'empty':c.ok?'ok':'fail';
  }
  let note='Проверьте доступность сервисов без обхода.';
  if(list.length)note=(s.report.direct?'Напрямую':'С Vetra')+' · '+timeOf(s.report.time);
  if(s.enabled&&!list.length)note=s.config.disableHealth?'Фоновые проверки выключены.':s.phase==='active'?'Ожидаю результаты.':'Проверка начнётся после подключения.';
  if(list.length)note+=' · '+list.filter(x=>x.ok&&!x.ignored).length+' из '+list.filter(x=>!x.ignored).length;
  if(s.stage==='preview')note='Во время пробы проверки на паузе.';
  if(checking)note=scanning?'Показан результат до подбора.':'Проверяю сервисы…';
  if($('probeNote').textContent!==note)$('probeNote').textContent=note;
  if(page==='home')checkScroll();
}
function renderHome(s,busy){
  const [title,subtitle,phase]=phaseCopy(s);
  if($('title').textContent!==title)$('title').textContent=title;
  if($('subtitle').textContent!==subtitle)$('subtitle').textContent=subtitle;
  $('hero').dataset.phase=phase;
  syncRibbon();
  const label=frame.repair?'Восстановить':!s.enabled&&s.phase==='failed'?'Повторить':s.enabled?'Выключить':'Включить';
  $('power').querySelector('span').textContent=label;
  $('power').disabled=busy||['starting','stopping'].includes(s.phase);
  const scanning=['scan','confirm'].includes(s.stage),trial=s.stage==='preview';
  $('standardPlan').hidden=trial;
  $('trialPlan').hidden=!trial;
  $('cancelTrial').disabled=busy;
  if(trial)$('trialProfile').textContent='YouTube · '+nameOf(s.current.video||s.current.main);
  $('planOpen').disabled=scanning||busy||frame.repair;
  const current=s.current?.main?s.current:s.config.plan;
  const p=nameOf(current.main),movie=current.video?nameOf(current.video):'';
  $('planText').textContent=s.config.auto?(s.config.disableHealth?'Для этой сети':'Автоматически'):'Вручную';
  const desc=movie?p+' · YouTube '+movie:p;
  $('planInfo').textContent=scanning?desc:s.config.auto&&!s.enabled?'Базовый профиль · '+p:desc;
  $('planInfo').title=desc;
  $('scan').disabled=busy||s.phase!=='active'||s.stage==='check'||frame.repair;
  $('scan').title=scanning?'Вернуться к рабочему профилю':s.phase==='active'?'Подобрать профиль':'Для подбора включите Vetra';
  $('scan').querySelector('span').textContent=scanning?'Отменить':'Подобрать';
  icon($('scan').querySelector('i'),scanning?'x':'spark');
  $('scanTrack').hidden=!scanning;
  $('scanBar').style.width=(s.total>0?100*s.attempt/s.total:0)+'%';
  renderChecks(s,busy,scanning);
  updateClock();
}
$('power').onclick=()=>post(frame.repair?'repair':state().enabled||state().phase==='failed'?'stop':'enable');
$('scan').onclick=()=>{
  if(['scan','confirm'].includes(state().stage)){post('cancel');return}
  modal('Подобрать стратегию?','Сначала проверю текущий вариант. Если часть сервисов недоступна, начну перебор. Это может занять несколько минут. Во время смены профиля возможны короткие перерывы.','Начать',()=>post('search'));
};
$('probe').onclick=()=>post('check');
$('tryVideo').onclick=()=>{
  if(!dirty()&&state().phase==='active'&&!state().stage){
    openPage('home',true);post('try-video');
  }
};
$('cancelTrial').onclick=()=>post('cancel');
$('nextTrial').onclick=()=>post('try-video');
$('keepTrial').onclick=()=>post('keep-video');
$('probeHelp').onclick=()=>modal('Что проверяет Vetra','По кнопке «Проверить» Vetra обращается к адресам из списка на этом экране. В фоне и при подборе пропускает Roblox и Twitch. Для выбранных вами сайтов из «Мои» выполняется только проверка соединения TLS и сертификата.\n\nСерверы видят ваш IP и время запроса. Vetra не передаёт им cookies, журнал или список сайтов. Фоновые проверки можно выключить в разделе «Стратегия».');
function drawLog(s){
  const entries=s.events||[];
  const key=JSON.stringify(entries);
  if(logKey===key)return;
  logKey=key;
  const list=$('events');list.replaceChildren();
  if(!entries.length){list.append(empty('clock','Событий пока нет','Здесь появятся подключения, паузы и результаты подбора.'));return}
  for(const e of entries){
    const row=element('div','event');
    row.append(element('time','',timeOf(e.time)),element('span','',e.message));
    list.append(row);
  }
}
// Build an allowlisted snapshot. Never pass the journal, errors, watch
// results, timings, file paths or addresses through to the clipboard.
function publicReport(){
  const s=state(),c=s.config;
  const version=v=>typeof v==='string' && /^\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(v)?v:'?';
  const lines=[
    'Vetra '+version(s.version)+' · zapret2 '+version(frame.engine)+' · Flowseal '+version(frame.flowseal),
    (s.phase==='active'?'Обход включён':'Обход неактивен')+' · '+(c.auto?'автоподбор':'вручную'),
    'Профиль '+nameOf(s.current?.main||c.plan.main)+(s.current?.video?' · YouTube '+nameOf(s.current.video):''),
    c.systemDNSOnly?'Только системный DNS':s.dnsIssue?'Подбор адресов недоступен':'Разрешён подбор адресов'
  ];
  const rows=[];
  for(const [id,title] of endpointInfo){
    const c=s.report?.checks?.find(check=>check.id===id);
    if(!c)continue;
    const label=c.ignored?'пропущен':c.ok?'OK':Object.hasOwn(issues,c.issue)?issues[c.issue]:
      c.issue==='http'&&Number.isInteger(c.code)&&c.code>=100&&c.code<=599?'HTTP '+c.code:'ошибка';
    rows.push(title+' · '+label);
  }
  if(rows.length)lines.push('',s.report.direct?'Проверка напрямую':'Проверка через Vetra',...rows);
  else lines.push('Встроенные проверки ещё не выполнялись.');
  return lines.join('\n');
}
$('copyLog').onclick=()=>{
  const text=publicReport();
  modal('Отчёт для GitHub',text+'\n\nСкопируйте текст и проверьте его перед публикацией. Vetra ничего не отправляет.', 'Копировать',()=>{
    const input=element('textarea');
    input.value=text;input.style.position='fixed';input.style.left='-9999px';document.body.append(input);input.select();
    const ok=document.execCommand('copy');input.remove();$('copyLog').focus();
    toast(ok?'Отчёт скопирован.':'Откройте отчёт, выделите нужный текст и нажмите ⌘C.');
  });
  $('dialogText').dataset.report='true';
};
function empty(kind,title,note){
  const el=element('div','empty');
  el.append(symbol(kind),element('strong','',title),element('p','',note));return el;
}
function setList(target){
  tab=target;siteKey='';
  $('domain').value='';fieldError('');
  all('[data-list]').forEach(n=>n.setAttribute('aria-pressed',String(n.dataset.list===target)));
  $('listHint').textContent=target==='include'?'Vetra обрабатывает домен и его поддомены. В подбор можно включить до трёх сайтов.':target==='exclude'?'Пропускать эти сайты без обработки по имени домена.':'Базовые списки YouTube и общих сайтов из Flowseal. Чтобы пропустить сайт, добавьте его в исключения.';
  $('domain').placeholder=target==='built'?'Найти домен':'Например, example.com';
  $('domain').setAttribute('aria-label',target==='built'?'Поиск по списку':'Домен сайта');
  icon($('fieldIcon'),target==='built'?'search':'globe');
  $('addDomain').hidden=target==='built';$('saveNote').hidden=target==='built';
  if(frame)renderSites(state(),Boolean(frame.busy));
}
all('[data-list]').forEach(n=>n.onclick=()=>setList(n.dataset.list));
function fieldError(message){
  $('fieldError').textContent=message;$('domain').setAttribute('aria-invalid',String(!!message));
}
function normalize(input){
  const raw=input.trim();
  if(!raw||/^(?!https?:)[a-z][a-z0-9+.-]*:\/\//i.test(raw)||/[\s\\@<>"'\x00-\x1f]/.test(raw))return '';
  try{
    const url=new URL(/^https?:\/\//i.test(raw)?raw:'https://'+raw);
    if(!url.hostname||url.port||url.password||url.username)return '';
    const host=url.hostname.toLowerCase().replace(/\.$/,'');
    if(host.length>253||!host.includes('.')||!/^[a-z0-9.-]+$/.test(host)||!/^([a-z]{2,63}|xn--[a-z0-9-]{2,59})$/.test(host.split('.').pop()))return '';
    if(host.split('.').some(p=>!/^([a-z0-9]|[a-z0-9][a-z0-9-]{0,61}[a-z0-9])$/.test(p)))return '';
    return host;
  }catch{return ''}
}
function matches(host,rules){return rules.some(s=>s===host||host.endsWith('.'+s))}
function renderSites(s,busy){
  const query=tab==='built'?$('domain').value.toLowerCase().trim():'';
  const entries=tab==='built'?builtIn.filter(x=>x.includes(query)):s.config[tab]||[];
  const disabled=busy||frame.repair||['scan','confirm','preview'].includes(s.stage);
  $('addDomain').disabled=disabled||!$('domain').value.trim();
  $('domain').disabled=tab!=='built'&&disabled;
  const key=JSON.stringify([tab,entries,disabled,s.config.exclude,s.config.watch,s.config.disableDirect]);
  if(siteKey===key)return;
  siteKey=key;
  const list=$('siteList');list.replaceChildren();
  $('domainCount').textContent=tab==='built'?entries.length+' из '+builtIn.length:'Доменов в списке · '+entries.length;
  if(!entries.length){list.append(tab==='built'?empty('search','Ничего не найдено','Попробуйте другую часть домена.'):tab==='include'?empty('globe','Добавьте первый сайт','Основные сервисы уже есть во встроенном списке.'):empty('list','Исключений пока нет','Укажите сайты, которые должны работать напрямую.'));return}
  for(const host of entries){
    const row=element('div','site-row');
    row.append(symbol('globe'),element('span','',host.replace(/^\^/,'')));
    if(tab==='built'){
      const label=matches(host.replace(/^\^/,''),s.config.exclude)?'Исключён':host==='live-video.net'&&!s.config.disableDirect?'Напрямую':host.startsWith('^')?'Точный адрес':'С поддоменами';
      row.append(element('small','',label));
    }else{
      if(tab==='include'){
        const watched=(s.config.watch||[]).includes(host);
        const pin=plainBtn(watched?'В подборе':'Включить в подбор','small outline site-watch');
        pin.setAttribute('aria-pressed',String(watched));
        pin.setAttribute('aria-label',(watched?'Убрать из подбора ':'Включить в подбор ')+host);
        if(watched)pin.prepend(symbol('ok'));
        pin.disabled=disabled;
        pin.onclick=()=>{
          const save=()=>{
            const cfg=clone(state().config),current=cfg.watch||[];
            cfg.watch=watched?current.filter(x=>x!==host):[host,...current];
            siteAction='watch';post('configure',{config:cfg});
          };
          if(watched){save();return}
          if(state().config.watch?.length>=3){modal('Выбрано три сайта','Сначала уберите один из сайтов из подбора. Обход для него продолжит работать.');return}
          modal('Проверять '+host+'?','При подборе профиля, фоновых и ручных проверках Vetra будет устанавливать TLS-соединение с этим доменом. Содержимое страниц не запрашивается. Убрать сайт из подбора можно в любой момент.','Включить',save);
        };
        row.append(pin);
      }
      const remove=plainBtn('','circle');icon(remove,'x');remove.disabled=disabled;
      remove.setAttribute('aria-label','Удалить '+host);remove.title='Удалить '+host;
      remove.onclick=()=>{
        const cfg=clone(state().config);cfg[tab]=cfg[tab].filter(x=>x!==host);
        if(tab==='include')cfg.watch=(cfg.watch||[]).filter(x=>x!==host);
        siteAction='remove';post('configure',{config:cfg});
      };
      row.append(remove);
    }
    list.append(row);
  }
}
$('domain').oninput=()=>{fieldError('');if(frame)renderSites(state(),!!frame.busy)};
$('domainForm').onsubmit=e=>{
  e.preventDefault();if(!frame||tab==='built'||operation||$('addDomain').disabled)return;
  const host=normalize($('domain').value);
  if(!host){fieldError('Введите домен или ссылку на сайт, например example.com.');return}
  const cfg=clone(state().config);
  if(cfg[tab].length>=180){fieldError('В списке уже 180 доменов. Удалите один, чтобы добавить новый.');return}
  if(matches(host,cfg[tab])){fieldError('Этот домен уже учтён в списке.');return}
  if(tab==='include'&&matches(host,cfg.exclude)){fieldError('Сначала удалите домен из исключений.');return}
  if(tab==='exclude'&&cfg.include.some(x=>matches(x,[host]))){fieldError('Сначала удалите этот домен или его поддомен из «Мои».');return}
  if(tab==='include'&&builtIn.some(h=>h==='^'+host||matches(host,[h]))){fieldError('Этот домен уже есть во встроенном списке.');return}
  cfg[tab].unshift(host);
  siteAction='add';post('configure',{config:cfg});
};
const planOptions=['auto','voice','ipset','systemDNSOnly','disableYouTubeDNS','disableDirect','disablePreviewDNS','twitchHD','twitch2K','externalPreviewDNS','disableHealth'];
const needsDNS=['disableYouTubeDNS','disablePreviewDNS','twitchHD','twitch2K','externalPreviewDNS'];
function drawPlan(s,busy){
  if(!draft)return;
  for(const key of planOptions){
    $(key).setAttribute('aria-checked',String(key.startsWith('disable')?!draft[key]:draft[key]));$(key).disabled=busy;
  }
  $('trialOption').hidden=!s.enabled||s.phase!=='active'||s.stage==='preview';
  $('tryVideo').disabled=busy||dirty()||!!s.stage;
  $('trialNote').textContent=dirty()?'Сначала сохраните изменения.':s.stage?'Дождитесь окончания проверки.':'Если страница открывается, а ролик зависает, попробуйте другой профиль на 90 секунд. Без подтверждения вернётся прежний.';
  $('dnsNote').textContent=draft.systemDNSOnly?'Vetra оставит DNS системы без изменений. Подбор адресов и внешние службы выключены.':s.dnsIssue||'Временные правила DNS действуют для всех пользователей Mac. Включите этот режим, чтобы оставить системный DNS и отключить внешние службы.';
  const nym=frame.kickModule&&!s.config.disableKick&&!draft.disableDirect&&!draft.systemDNSOnly&&
    !['kick.com','web.kick.com'].some(host=>matches(host,draft.include||[])||matches(host,draft.exclude||[]));
  const title=nym?'Roblox, Twitch и видео Kick напрямую':'Roblox, Twitch и Kick напрямую';
  $('directTitle').textContent=title;
  $('disableDirect').setAttribute('aria-label',title);
  $('directNote').textContent=nym
    ?s.kickRoute==='busy'?'Локальный порт 443 недоступен. Kick работает без Nym.'
    :s.phase==='active'&&s.dnsIssue?'Временный DNS недоступен. Kick работает без Nym.'
    :'Игра и видео идут напрямую. Для сайта и API Kick используется Nym. Управление в меню V → Kick.'
    :'Открывать игру, эфиры, чат и записи без обработки трафика. Это может затронуть другие сайты на тех же IP.';
  $('twitch2K').disabled=busy||!draft.twitchHD;
  $('twitch2KNote').textContent=!draft.twitchHD
    ?'Сначала включите Twitch HD. Для 1440p нужен источник в 2K и вход в Twitch.'
    :draft.twitch2K&&s.config.twitch2K?apiStatus(s)
    :'Направить весь API gql.twitch.tv через XBox DNS. Для 1440p войдите в Twitch и выберите качество в плеере.';
  $('externalPreviewDNS').disabled=busy||draft.disablePreviewDNS;
  $('externalNote').textContent=draft.disablePreviewDNS
    ?'Сначала включите «Резервный DNS для превью Roblox».'
    :'Если оба адреса Roblox недоступны, запросить tr.rbxcdn.com у Quad9 или Cloudflare по HTTPS.';
  $('twitchHDNote').textContent=draft.twitchHD&&s.config.twitchHD
    ?hdStatus(s)+' Выберите максимальное качество в плеере.'
    :'Получать список качеств через XBox DNS. Видео идёт напрямую. Качество зависит от записи или эфира, региона и плеера.';
  for(const key of needsDNS){
    $(key).closest('.option').dataset.dependent=draft.systemDNSOnly?'off':'on';
    if(draft.systemDNSOnly){$(key).disabled=true;$(key).setAttribute('aria-checked','false')}
  }
  $('manual').hidden=draft.auto;$('autoInfo').hidden=!draft.auto;
  const hint=id=>frame.profiles.find(p=>p.id===id)?.hint;
  $('mainHint').textContent=hint(draft.plan.main)||'Сайты, Discord и трафик QUIC.';
  $('videoHint').textContent=hint(draft.plan.video)||'Настройки видеосерверов YouTube. Варианты «Поток 9–12» меняют и HTTP/3.';
  $('mainValue').textContent=nameOf(draft.plan.main);
  $('videoValue').textContent=draft.plan.video?nameOf(draft.plan.video):'Как основной';
  $('mainPick').disabled=$('videoPick').disabled=busy;
  const a=s.current?.main?s.current:s.config.plan;
  $('activePlan').textContent=(s.enabled?'Сейчас · ':'При запуске · ')+nameOf(a.main)+(a.video?' / YouTube · '+nameOf(a.video):'');
  $('applyPlan').disabled=busy||!dirty()||frame.repair||['scan','confirm','preview'].includes(s.stage);
}
for(const key of planOptions){
  $(key).onclick=()=>{
    if(!draft||$(key).disabled)return;
    if(key==='systemDNSOnly'&&!draft.systemDNSOnly){
      draft.systemDNSOnly=true;
      draft.twitchHD=draft.twitch2K=draft.externalPreviewDNS=false;
      drawPlan(state(),false);return;
    }
    if(key==='twitchHD'&&!draft.twitchHD){
      const current=draft;
      modal('Включить Twitch HD?','XBox DNS помогает получить список качеств выше 720p. Только соединение с usher.ttvnw.net пойдёт через сервер провайдера. Видео и чат останутся на обычном маршруте.\n\nXBox DNS временно хранит ваш IP, домен и время обращения. Если сервис недоступен, Vetra вернёт обычный маршрут.','Включить',()=>{
        if(draft!==current||frame.busy)return;
        draft.twitchHD=true;drawPlan(state(),false);
      });return;
    }
    if(key==='twitch2K'&&!draft.twitch2K){
      if(!draft.twitchHD)return;
      const current=draft;
      modal('Включить Twitch 2K?','Помимо списка качеств, через XBox DNS пойдут все соединения с gql.twitch.tv на этом Mac. Это весь API Twitch на этом домене. Видео идёт напрямую.\n\nСодержимое защищено TLS. Провайдер временно хранит IP, домен и время. Для 1440p нужен вход в Twitch и источник в 2K.','Включить 2K',()=>{
        if(draft!==current||frame.busy||!draft.twitchHD)return;
        draft.twitch2K=true;drawPlan(state(),false);
      });return;
    }
    if(key==='externalPreviewDNS'&&!draft.externalPreviewDNS){
      if(draft.disablePreviewDNS)return;
      const current=draft;
      modal('Разрешить внешний DNS для превью?','Если картинка не загружается с двух серверов Roblox, Vetra запросит адрес tr.rbxcdn.com у Quad9, затем при необходимости у Cloudflare. Провайдер увидит ваш IP, домен и время запроса. Ссылки на картинки и данные аккаунта ему не передаются.','Разрешить',()=>{
        if(draft!==current||frame.busy||draft.disablePreviewDNS)return;
        draft.externalPreviewDNS=true;drawPlan(state(),false);
      });return;
    }
    draft[key]=!draft[key];
    if(key==='twitchHD'&&!draft.twitchHD)draft.twitch2K=false;
    if(key==='disablePreviewDNS'&&draft.disablePreviewDNS)draft.externalPreviewDNS=false;
    if(key==='auto')draft.plan=clone(draft.auto?state().config.plan:state().current);
    drawPlan(state(),!!frame.busy);
  };
}
$('applyPlan').onclick=()=>post('configure',{config:draft});
function closeOptions(returnFocus=true){
  if(!activePick)return;
  const n=activePick.btn;
  n.setAttribute('aria-expanded','false');
  $('choices').hidden=true;$('choices').replaceChildren();activePick=null;
  if(returnFocus)n.focus({preventScroll:true});
}
function hot(index,scroll=true){
  if(!activePick)return;
  let p=activePick;p.index=(index+p.items.length)%p.items.length;
  const items=[...$('choices').children];
  items.forEach((b,i)=>b.dataset.hot=String(i===p.index));
  $('choices').setAttribute('aria-activedescendant',items[p.index].id);
  if(scroll)items[p.index].scrollIntoView({block:'nearest'});
}
function pick(index){
  if(!activePick)return;
  const {key,items}=activePick;draft.plan[key]=items[index].id;
  if(draft.plan.main===draft.plan.video)draft.plan.video='';
  closeOptions();drawPlan(state(),false);
}
function positionChoices(){
  if(!activePick)return;
  const menu=$('choices'),r=activePick.btn.getBoundingClientRect();
  const down=innerHeight-r.bottom-16,up=r.top-16,above=down<224&&up>down;
  const width=Math.min(Math.max(222,r.width),innerWidth-24);
  menu.style.width=width+'px';
  menu.style.left=Math.max(12,Math.min(innerWidth-width-12,r.right-width))+'px';
  const visible=Math.max(2,Math.min(7,Math.floor(((above?up:down)-12)/36)));
  menu.style.maxHeight=(12+36*visible)+'px';
  menu.style.top=above?'auto':(r.bottom+6)+'px';
  menu.style.bottom=above?(innerHeight-r.top+6)+'px':'auto';
}
function options(key){
  const btn=$(key+'Pick');
  if(activePick?.btn===btn){closeOptions();return}
  closeOptions(false);
  const items=key==='main'?frame.profiles:[{id:'',name:'Как основной'},...frame.profiles.filter(p=>p.video&&p.id!==draft.plan.main)];
  if(!items?.length)return;
  const value=draft.plan[key];
  activePick={btn,key,items,index:Math.max(0,items.findIndex(p=>p.id===value)),search:'',last:0};
  const menu=$('choices');menu.replaceChildren();menu.hidden=false;
  btn.setAttribute('aria-expanded','true');
  menu.setAttribute('aria-label',key==='main'?'Основной профиль':'Профиль YouTube');
  items.forEach((o,i)=>{
    const choice=plainBtn(o.name,'choice');
    choice.id='choice-'+i;choice.tabIndex=-1;if(o.hint)choice.title=o.hint;
    choice.setAttribute('role','option');choice.setAttribute('aria-selected',String(o.id===value));
    if(o.id===value)choice.append(symbol('ok'));
    choice.onpointermove=()=>hot(i,false);choice.onclick=()=>pick(i);menu.append(choice);
  });
  positionChoices();menu.focus({preventScroll:true});hot(activePick.index);
}
for(const key of ['main','video']){
  $(key+'Pick').onclick=()=>options(key);
  $(key+'Pick').onkeydown=e=>{if(e.key==='ArrowDown'||e.key==='ArrowUp'){e.preventDefault();e.stopPropagation();options(key)}};
}
document.addEventListener('pointerdown',e=>{if(activePick&&!$('choices').contains(e.target)&&!activePick.btn.contains(e.target))closeOptions(false)});
addEventListener('resize',positionChoices);
$('strategy').querySelector('.scroller').addEventListener('scroll',()=>closeOptions(false));
document.addEventListener('keydown',e=>{
  if($('dialog').open)return;
  if(activePick){
    const p=activePick;
    const moves={ArrowDown:1,ArrowUp:-1,PageDown:6,PageUp:-6};
    if(e.key==='Escape'||e.key==='Tab')closeOptions();
    else if(e.key==='Home')hot(0);
    else if(e.key==='End')hot(p.items.length-1);
    else if(e.key in moves)hot(p.index+moves[e.key]);
    else if(e.key==='Enter'||e.key===' ')pick(p.index);
    else if(e.key.length===1&&!e.metaKey&&!e.ctrlKey){
      const t=Date.now();p.search=(t-p.last>700?'':p.search)+e.key.toLowerCase();p.last=t;
      const i=p.items.findIndex(o=>o.name.toLowerCase().startsWith(p.search));if(i>=0)hot(i);
    }else return;
    if(e.key!=='Tab')e.preventDefault();
    return;
  }
  if(e.key==='Escape'&&page!=='home'){openPage('home');e.preventDefault()}
  if(e.metaKey&&e.key===','){openPage('settings');e.preventDefault()}
  if(e.metaKey&&e.key.toLowerCase()==='r'){if(!$('probe').disabled&&!dirty()){openPage('home');post('check')}e.preventDefault()}
});
function drawUpdates(busy){
  const u=frame.update||{},phase=u.phase||'';
  const checking=phase==='checking',downloading=phase==='downloading',installing=phase==='installing';
  const working=checking||downloading||installing||phase==='saving';
  const ready=phase==='ready',available=!!u.latest;
  const when=u.checked?new Date(u.checked*1000).toLocaleString('ru-RU',{day:'numeric',month:'short',hour:'2-digit',minute:'2-digit'}):'';
  let note='Проверять GitHub раз в сутки без входа. Скачивание по кнопке.';
  if(when)note='Новых версий нет · '+when+(u.automatic?' · Раз в сутки':'');
  if(available)note='Доступна Vetra '+u.latest+'. Скачивание по кнопке.';
  if(ready)note='Vetra '+u.latest+' готова. Подпись проверена.';
  if(u.message)note=u.message;
  if(checking)note='Проверяем последнюю версию на GitHub…';
  if(downloading)note=u.percent===100?'Проверяем архив…':'Загрузка Vetra '+u.latest+' · '+(u.percent||0)+'%';
  if(installing)note='Проверяем приложение и перезапускаем Vetra…';
  if($('updateInfo').textContent!==note)$('updateInfo').textContent=note;
  $('updateRow').dataset.phase=phase;
  $('updateRow').dataset.available=String(available&&!working&&!u.message);
  $('updateAuto').setAttribute('aria-checked',String(!!u.automatic));
  $('updateCheck').disabled=$('updateAuto').disabled=busy||working;
  $('updateCheck').dataset.busy=String(checking);
  $('updateCheck').querySelector('span').textContent=checking?'Проверяем…':'Проверить обновления';
  $('updateDownload').hidden=!available||working||ready;
  $('updateInstall').hidden=!ready;
  $('updateCancel').hidden=!downloading;
  $('updateDownload').disabled=$('updateInstall').disabled=$('updateCancel').disabled=busy;
  $('remove').disabled=busy||working;
  $('quit').disabled=installing;
}
for(const [id,op] of Object.entries({updateCheck:'check',updateDownload:'download',updateCancel:'cancel',updateInstall:'install'})){
  $(id).onclick=()=>post('update-'+op);
}
$('updateAuto').onclick=()=>post('update-auto',{value:frame.update?.automatic?'off':'on'});
function drawSettings(s,busy){
  $('about').textContent='Vetra '+(frame.update?.current||s.version);
  $('versions').textContent='zapret2 '+frame.engine+' · Flowseal '+frame.flowseal+' · IPv4';
  $('login').setAttribute('aria-checked',String(!!frame.login));
  $('login').disabled=busy;$('forget').disabled=busy||!s.installed||frame.repair||!!s.stage;
  $('remove').hidden=!s.installed&&!frame.stored&&!frame.localData;$('repair').hidden=!frame.repair;
  $('repair').disabled=busy;drawUpdates(busy);
  $('serviceInfo').textContent=frame.repair?'Служба не отвечает или требует обновления.':s.installed?(s.enabled?'При закрытии окна обход остаётся активным. Полный выход завершит сеанс.':'Обход выключен. Сеанс доступен до выхода из Vetra.'):'Разрешение администратора запрашивается один раз за сеанс Vetra.';
}
$('login').onclick=()=>post('login',{value:frame.login?'off':'on'});
$('loginItems').onclick=()=>post('settings');
$('forget').onclick=()=>modal('Сбросить выбор профилей?','Vetra заново подберёт вариант при следующем подключении. Ваши домены сохранятся.','Сбросить',()=>post('forget'));
$('remove').onclick=()=>modal('Сбросить данные Vetra?','Vetra завершит сеанс, снимет свои правила и удалит профили, настройки обоих прокси Telegram, списки сайтов и сохранённый в Связке ключей пароль SSH. Прокси в Telegram нужно отключить отдельно. Приложение и параметры входа macOS останутся на Mac.','Удалить',()=>post('remove'));
$('repair').onclick=()=>post('repair');
$('quit').onclick=()=>state().enabled||telegramRunning()?modal('Выключить и выйти?',(telegramRunning()?((!tgSSHRunning()||frame.telegram?.remembered)?'Прокси Telegram остановится до следующего запуска Vetra. ':'Прокси Telegram остановится. Отключите его в клиенте. '):'')+(state().enabled?'Обход прекратится. ':'')+'Чтобы оставить Vetra в строке меню, закройте только окно.','Выйти',()=>post('quit')):post('quit');
function render(){
  if(!frame)return;
  const s=state(),busy=Boolean(frame.busy);
  applyTheme();
  $('theme').disabled=busy;
  $('preferences').disabled=busy;
  const available=!!frame.update?.latest;
  $('preferences').dataset.update=String(available);
  $('preferences').setAttribute('aria-label',available?'Настройки. Доступна Vetra '+frame.update.latest:'Настройки');
  $('preferences').title=available?'Доступна Vetra '+frame.update.latest:'Настройки (⌘,)';
  $('power').disabled=busy;
  renderHome(s,busy);
  renderTelegram(frame.telegram||{phase:"off"},busy);
  if(page==='sites')renderSites(s,busy||s.stage==='preview');
  if(page==='log')drawLog(s);
  if(page==='settings')drawSettings(s,busy);
  if(page==='strategy')drawPlan(s,busy);
}
window.vetraRender=input=>{
  if(!input?.state?.config)return;
  const finishing=!input.busy?operation:'';
  // A menu change while this page is open must not be overwritten when
  // the user saves other unfinished edits in the panel.
  if(draft&&state()&&['twitchHD','twitch2K'].some(k=>state().config[k]!==input.state.config[k])){
    draft.twitchHD=!draft.systemDNSOnly&&!!input.state.config.twitchHD;
    draft.twitch2K=draft.twitchHD&&!!input.state.config.twitch2K;
  }
  frame={...input,profiles:input.profiles||frame?.profiles||[]};
  if(!input.busy)operation='';
  if(input.page&&input.page!==page)openPage(input.page);
  if(state().stage==='preview'&&page==='strategy'&&!dirty())openPage('home',true);
  if(finishing==='configure'){
    if(input.error&&page==='sites'){fieldError(input.error)}
    else if(!input.error){
      if(page==='strategy')openPage('home',true);
      if(page==='sites'&&siteAction==='add'){$('domain').value='';fieldError('');$('siteList').scrollTop=0}
    }
    siteAction='';
  }
  render();
  if(finishing==='configure'&&page==='sites'&&!$('domain').disabled)$('domain').focus({preventScroll:true});
  if(input.error&&!(finishing==='configure'&&page==='sites'))modal('Не удалось выполнить действие',input.error);
  else if(input.notice)toast(input.notice);
};
// AppKit receives geometry only. It owns the actual mouse-down event.
function installHeader(){
  const target=window.webkit?.messageHandlers?.vetraHeader;
  if(!target)return;
  const nodes=all('header,header .brand,header nav,header .header-tools,main');
  let previous='';
  const update=()=>{
    const [bar,brand,nav,tools,main]=nodes.map(el=>el.getBoundingClientRect());
    const geometry=JSON.stringify([innerWidth,innerHeight,Math.floor(bar.top),Math.ceil(bar.bottom),
      Math.ceil(brand.right),Math.floor(nav.left),Math.ceil(nav.right),Math.floor(tools.left),Math.floor(main.top)]);
    if(previous!==geometry){target.postMessage(geometry);previous=geometry}
  };
  const observer=new ResizeObserver(update);
  nodes.forEach(el=>observer.observe(el));
  addEventListener('resize',update);
  document.fonts.ready.then(update);
  update();
}
installHeader();
initTelegram();
applyTheme();
if(window.webkit?.messageHandlers?.vetra){
  post('ready');
  setTimeout(()=>{if(!frame)post('ready')},1800);
}else{
  $('title').textContent='Откройте Vetra';
  $('subtitle').textContent='Запустите приложение из папки «Программы» на Mac.';
}

