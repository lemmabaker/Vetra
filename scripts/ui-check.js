async page => {
 const root='http://127.0.0.1:18744';
 const checks=[],errors=[],network=[];
 const verify=(value,message)=>{if(!value)throw Error(message);checks.push(message)};
 const at=id=>page.locator('#'+id),show=selector=>page.locator(selector).click({timeout:2500});
 const tick=()=>page.waitForTimeout(210);
 const photo=async name=>{await tick();await page.screenshot({path:name+'.png'})};
 const viewport=(width,height)=>page.setViewportSize({width,height});
 const post=async data=>{
  const res=await page.request.post(root+'/bridge',{headers:{'Content-Type':'application/json','Origin':root},data});
  if(!res.ok())throw Error('preview request '+res.status());
  return res.json()
 };
 const idle=()=>page.waitForFunction(()=>!operation&&!frame?.busy,null,{timeout:8500});
 const reset=async()=>{
  await post({op:'theme',value:'system'});
  await post({op:'configure',config:{plan:{main:'general',video:''},voice:true,ipset:false,auto:true,include:[],exclude:[]}})
 };
 page.on('pageerror',err=>errors.push(err.message));
 page.on('request',req=>{if(/^https?:/.test(req.url())&&!req.url().startsWith(root+'/'))network.push(req.url())});
 await reset();
 await page.exposeFunction('bridgeQA',msg=>post(JSON.parse(msg)));
 await page.addInitScript(()=>{
  window.webkit={messageHandlers:{vetraHeader:{postMessage:msg=>window.headerQA=JSON.parse(msg)},vetra:{postMessage:async msg=>{
   window.vetraRender(await window.bridgeQA(msg))
  }}}}
 });
 await viewport(820,604);
 await page.emulateMedia({colorScheme:'dark',reducedMotion:'reduce'});
 await page.goto(root);
 await at('power').waitFor();
 await page.waitForFunction(()=>!document.querySelector('#power').disabled);
 await page.evaluate(()=>document.fonts.ready);
 const summary=await page.locator('body').ariaSnapshot();
 verify(summary.includes('Обход выключен')&&summary.includes('Сайты')&&summary.includes('Настройки'),'Accessible overview');
 verify(await page.locator('.result').count()===10,'Ten service endpoints');
 verify(await page.evaluate(()=>document.fonts.check('500 14px Onest')),'Local font is loaded');
 verify(await at('scan').isDisabled(),'No scanning while off');
 verify(await page.evaluate(()=>!clockTimer),'No overview timer when disabled');
 const testHeader=async tag=>{
  await page.waitForFunction(()=>window.headerQA?.[0]===innerWidth&&window.headerQA?.[1]===innerHeight,null,{timeout:3000});
  verify(await page.evaluate(()=>{
   const [w,h,top,bottom,brand,left,right,tools,main]=window.headerQA;
   const content=[...document.querySelectorAll('header button')].map(e=>e.getBoundingClientRect());
   return top>=30&&top<=48&&main<=116&&brand>90&&left>brand&&right<tools&&tools<w-66&&
    content.every(b=> b.top>=top&&b.bottom<=bottom&&(b.right<=brand||b.left>=left&&b.right<=right||b.left>=tools))
  }),'Native drag regions clear buttons '+tag);
 };
 await testHeader('normal');
 await photo('Vetra-Dark');
 const direct=await post({op:'status'});
 verify(!direct.state.enabled&&!direct.state.installed,'Preview has no system service');
 await show('#probe');
 await idle();
 verify(await page.evaluate(()=>state().report.direct&&state().report.checks.length===10),'Offline check through the preview bridge');
 for(const [id,word] of [['roblox','загрузчика'],['places','PNG'],['twitch','плеере']]){
  await show('#result-'+id);
  verify((await at('dialogText').innerText()).includes(word),'Accurate detail '+id);
  await page.keyboard.press('Escape');
 }
 await show('#result-gateway');
 verify((await at('dialogText').innerText()).includes('gateway.discord.gg'),'Gateway details');
 await page.keyboard.press('Escape');
 verify(!await at('dialog').isVisible(),'Escape dismisses details');
 await show('#probeHelp');
 verify((await at('dialogText').innerText()).includes('сертификата'),'Explains certificates');
 verify((await at('dialogText').innerText()).includes('пропускает Roblox и Twitch'),'Background scope disclosed');
 await show('#closeDialog');
 await show('#theme');await idle();
 verify(await page.evaluate(()=>document.documentElement.dataset.theme==='light'),'Light theme');
 await show('nav [data-open=sites]');
 const input=at('domain');
 verify((await input.getAttribute('placeholder')).includes('example.com')&&await at('addDomain').isDisabled(),'Placeholder and empty-state button');
 const border=await page.locator('.field').evaluate(n=>getComputedStyle(n).borderColor);
 await input.focus();await tick();
 verify(await page.locator('.field').evaluate(n=>getComputedStyle(n).borderColor)!==border,'Focus is visible');
 for(const bad of ['hello world','127.0.0.1','ftp://test.invalid','https://' + ['fixture:invalid','example.org'].join('@'),'x.y','a.b4','*.example.org','test.org:999','https://a.com\\oops','-example.com']){
  await input.fill(bad);await input.press('Enter');
  verify(await input.getAttribute('aria-invalid')==='true','Refuse '+bad.split(':')[0])
 }
 await photo('Sites-Error');
 await input.fill('https://пример.рф/test?q=1');await input.press('Enter');await idle();
 verify((await at('siteList').innerText()).includes('xn--e1afmkfd.xn--p1ai'),'IDNA normalization');
 await input.fill('https://Example.org/path');await input.press('Enter');await idle();
 verify(await input.inputValue()===''&&(await at('siteList').innerText()).includes('example.org'),'Saved hostname only');
 const custom=page.getByRole('button',{name:'Включить в подбор example.org',exact:true});
 await custom.click();verify(await at('dialog').isVisible(),'Explicit opt-in before a site is checked');
 await page.keyboard.press('Escape');
 verify(await page.evaluate(()=>!state().config.watch?.length),'Dismissed opt-in makes no changes');
 await custom.click();await show('#dialogButtons .filled');await idle();
 verify(await page.evaluate(()=>state().config.watch?.[0]==='example.org'),'User selected one domain');
 await photo('Sites-OptIn');
 await show('nav [data-open=home]');
 verify(await page.locator('.result').count()===11,'Optional endpoint on dashboard');
 await show('#probe');await idle();
 const customCheck=await page.evaluate(()=>state().report.checks.find(c=>c.id==='site:example.org'));
 verify(customCheck&&typeof customCheck.ok==='boolean'&&!customCheck.code,'TLS-only site check through offline bridge');
 await page.locator('[id="result-site:example.org"]').click();
 verify((await at('dialogText').innerText()).includes('TLS'),'TLS-only diagnostic detail');
 await page.keyboard.press('Escape');
 await show('nav [data-open=sites]');
 await input.fill('www.example.org');await input.press('Enter');
 verify((await at('fieldError').innerText()).includes('уже'),'Subdomain duplicate');
 await show('[data-list=exclude]');await input.fill('example.org');await input.press('Enter');
 verify((await at('fieldError').innerText()).includes('Сначала'),'Exclude/include conflict');
 await input.fill('private.example.org');await input.press('Enter');await idle();
 verify((await at('siteList').innerText()).includes('private.example.org'),'Narrow exclusion');
 await show('[data-list=built]');
 verify((await at('domainCount').innerText()).includes('81 из 81'),'Built-in domain list');
 await input.fill('youtu');await photo('Sites-Search');
 verify((await at('siteList').innerText()).includes('youtube.com'),'Search');
 await input.fill('unmatchedhost.invalid');
 verify((await at('siteList').innerText()).includes('Ничего не найдено'),'Empty search');
 await show('[data-list=include]');
 await show('button[aria-label="Удалить example.org"]');await idle();
 verify(!(await at('siteList').innerText()).includes('example.org')&&await page.evaluate(()=>!state().config.watch.length),'Delete domain and stop custom checks');
 await show('nav [data-open=home]');
 await show('#planOpen');
 verify(await at('applyPlan').isDisabled()&&!await at('manual').isVisible(),'No dirty automatic profile');
 verify((await at('twitchHD').getAttribute('aria-checked'))==='false','HD is opt-in');
 const kickFrame=async (module,disabled,route='')=>page.evaluate(([module,disabled,route])=>{
   const f=clone(frame);f.kickModule=module;f.state.kickRoute=route;
   if(disabled)f.state.config.disableKick=true;else delete f.state.config.disableKick;
   window.vetraRender(f)
 },[module,disabled,route]);
 const directLabel=async()=>at('disableDirect').getAttribute('aria-label');
 verify(!(await at('directNote').innerText()).includes('Nym'),'No optional module in standard build');
 await kickFrame(true,false,'armed');
 verify((await at('directNote').innerText()).includes('Nym')&&await directLabel()==='Roblox, Twitch и видео Kick напрямую','Separate Kick site and content routes');
 await at('disableDirect').scrollIntoViewIfNeeded();
 await photo('Kick-Background');
 await viewport(635,532);
 await at('disableDirect').focus();await tick();
 verify(await page.evaluate(()=>{
   const note=$('directNote'),button=$('disableDirect'),label=$('directTitle');
   const b=button.getBoundingClientRect(),r=note.getBoundingClientRect();
   return document.activeElement===button&&note.scrollWidth<=note.clientWidth+1&&label.scrollWidth<=label.clientWidth+1&&r.right<b.left&&b.right<=innerWidth
 }),'Kick control fits a narrow window and remains keyboard accessible');
 await photo('Kick-Compact');
 await viewport(820,604);
 await kickFrame(true,false,'busy');
 verify((await at('directNote').innerText()).includes('443'),'Kick listener conflict explained');
 await kickFrame(true,true);
 verify(await at('applyPlan').isDisabled()&&!(await at('directNote').innerText()).includes('Nym'),'Menu opt-out creates no stale panel edits');
 await kickFrame(false,false);
 verify(await directLabel()==='Roblox, Twitch и Kick напрямую','Original direct label restored');
 verify(await at('twitch2K').isDisabled()&&await at('twitch2K').getAttribute('aria-checked')==='false','2K requires its own separate opt-in and HD');
 await at('twitchHD').focus();await page.keyboard.press('Space');
 verify((await at('dialogText').innerText()).includes('usher.ttvnw.net')&&(await at('dialogText').innerText()).includes('IP'),'Exact scope and privacy disclosure');
 await photo('Twitch-HD-Consent');
 await page.keyboard.press('Escape');
 verify((await at('twitchHD').getAttribute('aria-checked'))==='false'&&await at('applyPlan').isDisabled(),'HD cancelled without changing settings');
 await show('#twitchHD');await show('#dialogButtons .filled');
 verify((await at('twitchHD').getAttribute('aria-checked'))==='true'&&!await at('applyPlan').isDisabled(),'Opt in does not save until Apply');
 await show('#applyPlan');await idle();
 verify(await page.evaluate(()=>state().config.twitchHD),'HD saved');
 await show('#planOpen');
 verify((await at('twitchHDNote').innerText()).includes('включится'),'HD status when service is stopped');
 await page.evaluate(()=>{const f=clone(frame);f.state.phase='active';f.state.enabled=true;f.state.twitchRoute='fallback';window.vetraRender(f)});
 verify((await at('twitchHDNote').innerText()).includes('обычный маршрут'),'Fallback to network DNS visible');
 await page.evaluate(()=>{const f=clone(frame);f.state.twitchRoute='hd';window.vetraRender(f)});
 verify((await at('twitchHDNote').innerText()).includes('доступен через XBox DNS'),'HD route connected');
 await at('twitchHD').focus();await photo('Twitch-HD-Connected');
 verify(await at('twitch2K').isEnabled()&&await at('twitch2K').getAttribute('aria-checked')==='false','Enabling HD did not silently route API');
 await at('twitch2K').focus();await page.keyboard.press('Space');
 const apiDialog=await at('dialogText').innerText();
 verify(['XBox DNS','gql.twitch.tv','все соединения','IP','домен','время','TLS'].every(s=>apiDialog.includes(s)),'API provider and metadata disclosed');
 verify(await page.evaluate(()=>document.activeElement?.textContent==='Отмена'),'Safe initial keyboard action');
 await photo('Twitch-2K-Consent');
 await page.keyboard.press('Escape');
 verify(await at('twitch2K').getAttribute('aria-checked')==='false'&&await at('applyPlan').isDisabled(),'2K cancelled without changing HD');
 await show('#twitch2K');await show('#dialogButtons .filled');
 verify(await at('twitch2K').getAttribute('aria-checked')==='true'&&await page.evaluate(()=>!state().config.twitch2K),'2K draft pending save');
 await show('#applyPlan');await idle();
 verify(await page.evaluate(()=>state().config.twitchHD&&state().config.twitch2K),'Explicit 2K opt-in saved');
 await show('#planOpen');
 await page.evaluate(()=>{const f=clone(frame);f.state.phase='active';f.state.enabled=true;f.state.twitchRoute='hd';f.state.twitchAPIRoute='fallback';window.vetraRender(f)});
 verify((await at('twitch2KNote').innerText()).includes('напрямую')&&(await at('twitchHDNote').innerText()).includes('через XBox DNS'),'API fallback independent of HD');
 await page.evaluate(()=>{const f=clone(frame);f.state.twitchAPIRoute='hd';window.vetraRender(f);document.getElementById('twitch2K').closest('.option').scrollIntoView({block:'center'})});
 verify((await at('twitch2KNote').innerText()).includes('gql.twitch.tv доступен'),'2K connection state');
 await photo('Twitch-2K-Connected');
 await show('#disableHealth');
 await page.evaluate(()=>{const f=clone(frame);f.state.config.twitch2K=false;window.vetraRender(f)});
 verify(await at('twitch2K').getAttribute('aria-checked')==='false'&&await at('disableHealth').getAttribute('aria-checked')==='false','Menu opt-out survives unrelated panel edit');
 await show('#disableHealth');
 await page.evaluate(()=>{const f=clone(frame);f.state.config.twitch2K=true;window.vetraRender(f)});
 verify(await at('twitch2K').getAttribute('aria-checked')==='true'&&await at('applyPlan').isDisabled(),'Menu opt-in synchronized without dirty state');
 await show('#twitch2K');await show('#applyPlan');await idle();
 verify(await page.evaluate(()=>state().config.twitchHD&&!state().config.twitch2K),'2K can be removed while keeping HD');
 await show('#planOpen');await show('#twitch2K');await show('#dialogButtons .filled');
 await page.evaluate(()=>{const f=clone(frame);f.state.phase='off';f.state.enabled=false;f.state.twitchRoute='';window.vetraRender(f)});
 await show('#twitchHD');
 verify(await at('twitch2K').isDisabled()&&await at('twitch2K').getAttribute('aria-checked')==='false','Turning off HD revokes both consents');
 await show('#applyPlan');await idle();
 verify(await page.evaluate(()=>!state().config.twitchHD),'HD opt-out saved without an extra dialog');
 for(const [route,expected] of [['video-ready','защищённое соединение'],['video-unknown','не ответил'],['video-partial','Часть видеосерверов']]){
  await page.evaluate(r=>{const s=clone(frame);s.state.enabled=true;s.state.phase='active';s.state.youtubeRoute=r;window.vetraRender(s)},route);
  await show('#result-video');
  verify((await at('dialogText').innerText()).includes(expected),'YouTube edge state '+route);
  if(route==='video-partial')await photo('YouTube-Edge');
  await page.keyboard.press('Escape');
 }
 await page.evaluate(()=>{const s=clone(frame);s.state.enabled=false;s.state.phase='off';delete s.state.youtubeRoute;window.vetraRender(s)});
 await show('#planOpen');
 await at('disableYouTubeDNS').focus();
 await photo('YouTube-Options');
 verify(await at('externalPreviewDNS').getAttribute('aria-checked')==='false','No external preview lookup by default');
 await at('externalPreviewDNS').focus();await page.keyboard.press('Space');
 verify((await at('dialogText').innerText()).includes('Cloudflare')&&(await at('dialogText').innerText()).includes('ваш IP'),'Preview providers disclosed');
 await page.keyboard.press('Escape');
 verify(await at('externalPreviewDNS').getAttribute('aria-checked')==='false','Opt-in dismissed');
 await show('#externalPreviewDNS');await show('#dialogButtons .filled');
 await show('#disableHealth');
 await photo('Privacy-Options');
 await show('#applyPlan');await idle();
 verify(await page.evaluate(()=>state().config.externalPreviewDNS&&state().config.disableHealth),'Explicit external consent saved and background checks off');
 await show('#planOpen');
 await show('#disableHealth');
 for(const id of ['disableYouTubeDNS','disableDirect','disablePreviewDNS']){
  verify((await at(id).getAttribute('aria-checked'))==='true','Enabled by default '+id);
  await at(id).focus();await page.keyboard.press('Space');
  verify((await at(id).getAttribute('aria-checked'))==='false'&&!await at('applyPlan').isDisabled(),'Keyboard disables '+id);
 }
 await show('#applyPlan');await idle();
 verify(await page.evaluate(()=>state().config.disableYouTubeDNS&&state().config.disableDirect&&state().config.disablePreviewDNS),'Separate network options saved');
 verify(await page.evaluate(()=>!state().config.externalPreviewDNS&&!state().config.disableHealth),'No stale external consent after disabling preview');
 await show('#result-video');
 verify((await at('dialogText').innerText()).includes('Проверка видеосерверов YouTube выключена'),'YouTube edge checks disabled');
 await page.keyboard.press('Escape');
 await show('#planOpen');
 verify(await at('externalPreviewDNS').isDisabled(),'External consent unavailable while preview disabled');
 await show('#disableYouTubeDNS');await show('#disableDirect');await show('#disablePreviewDNS');
 await show('#applyPlan');await idle();
 verify(await page.evaluate(()=>!state().config.disableYouTubeDNS&&!state().config.disableDirect&&!state().config.disablePreviewDNS),'Restore independent routes');
 await show('#planOpen');await photo('Network-Settings');
 await show('#auto');await at('mainPick').focus();
 await page.keyboard.press('ArrowDown');
 verify(await at('choices').isVisible()&&await page.getByRole('option').count()===40,'Keyboard opens 40 options');
 await page.keyboard.press('End');
 verify(await at('choices').evaluate(n=>n.scrollTop>0&&n.getAttribute('aria-activedescendant')==='choice-39'),'Scroll to last option');
 await photo('Profiles-Keyboard');
 await page.keyboard.press('Enter');
 verify((await at('mainValue').innerText())==='EXP'&&await at('mainPick').getAttribute('aria-expanded')==='false','Enter picks and closes');
 await show('#videoPick');
 verify(await page.getByRole('option',{name:'ALT5',exact:true}).count()===0,'No unsupported video choice');
 verify(await page.getByRole('option',{name:'Discord 1',exact:true}).count()===0,'No duplicate Discord video choices');
 await show('#choices [role=option]:nth-child(3)');
 verify((await at('videoHint').innerText()).includes('видеопотока'),'Narrow video strategy hint');
 await show('#videoPick');
 await page.getByRole('option',{name:'Поток 9',exact:true}).click();
 verify((await at('videoHint').innerText()).includes('HTTP/3'),'Media HTTP/3 strategy hint');
 await photo('Video-HTTP3');
 await show('#videoPick');
 await page.keyboard.press('Home');await page.keyboard.press('ArrowDown');await page.keyboard.press('Enter');
 verify((await at('videoValue').innerText())==='General','Independent video profile');
 await show('#videoPick');await page.keyboard.press('Escape');
 verify(await page.evaluate(()=>document.activeElement.id==='videoPick'),'Focus returns after Escape');
 await show('nav [data-open=log]');
 verify(await at('dialog').isVisible(),'Protect unsaved changes');
 await page.keyboard.press('Escape');
 await show('#applyPlan');await idle();
 verify(await at('home').isVisible()&&(await at('planInfo').innerText()).includes('EXP'),'Manual settings saved');
 await page.reload();await page.waitForFunction(()=>!!frame);
 verify(await page.evaluate(()=>state().config.plan.video==='general'&&state().config.plan.main==='general-exp'&&frame.theme==='light'),'Settings persisted on reload');
 await show('#planOpen');await show('#auto');await show('#applyPlan');await idle();
 await show('#preferences');await photo('Settings-Light');
 verify(await at('settings').locator('.scroller').evaluate(n=>n.scrollHeight<=n.clientHeight+1),'Settings fit standard window');
 verify(await at('remove').isVisible(),'Local data reset before first service activation');
 await show('#remove');await show('#dialogButtons .filled');await idle();
 verify(await page.evaluate(()=>!frame.localData&&!frame.stored&&!state().installed&&!state().config.include.length&&frame.theme==='system'),'Local-only reset without a privileged session');
 await show('[data-theme-choice=system]');await idle();
 await page.emulateMedia({colorScheme:'light',reducedMotion:'reduce'});
 await tick();
 verify(await page.evaluate(()=>document.documentElement.dataset.theme==='light'),'System color scheme');
 await show('nav [data-open=log]');
 verify(await at('copyLog').isEnabled(),'Report available even without a journal');
 await show('#copyLog');
 verify((await at('dialogText').innerText()).includes('Встроенные проверки ещё не выполнялись'),'Empty report');
 await page.keyboard.press('Escape');
 await show('nav [data-open=home]');await show('#planOpen');
 await show('#twitchHD');await show('#dialogButtons .filled');
 await show('#twitch2K');await show('#dialogButtons .filled');
 await show('#externalPreviewDNS');await show('#dialogButtons .filled');
 await show('#systemDNSOnly');
 verify(await page.evaluate(()=>draft.systemDNSOnly&&!draft.twitchHD&&!draft.twitch2K&&!draft.externalPreviewDNS&&needsDNS.every(n=>$(n).disabled&&$(n).getAttribute('aria-checked')==='false')),'System mode withdraws consent and blocks dependent controls');
 await show('#applyPlan');await idle();await page.reload();await page.waitForFunction(()=>!!frame);
 await show('#planOpen');
 verify(await at('twitchHD').isDisabled()&&await at('disableYouTubeDNS').isDisabled(),'System mode survives reload');
 await photo('DNS-Privacy');
 await show('#systemDNSOnly');
 verify(await at('twitchHD').getAttribute('aria-checked')==='false'&&await at('externalPreviewDNS').getAttribute('aria-checked')==='false','No implicit re-consent');
 await show('#applyPlan');await idle();
 await reset();await page.reload();await page.waitForFunction(()=>!!frame);await photo('Vetra-Light');
 // From here on only: synthetic states for visual regression. Never enable PF.
 await page.evaluate(()=>{
  const f=clone(frame);
  Object.assign(f.state,{installed:true,enabled:true,phase:'active',current:{main:'general-alt2',video:'general-alt14'},since:Date.now()-1245000});
  f.state.report={time:Date.now(),direct:false,plan:f.state.current,checks:endpointInfo.map(([id],i)=>({id,ok:i!==1,issue:i===1?'timeout':'',ms:30+5*i,code:i!==1?200:0}))};
  f.state.events=[{time:Date.now(),message:'Проверка интерфейса'}];f.theme='dark';
  window.vetraRender(f)
 });
 verify(await page.evaluate(()=>{
  const previous=clone(frame);
  const f=clone(frame);f.state.report.checks=[];f.kickModule=true;f.state.kickRoute='armed';
  f.state.config.twitchHD=true;f.state.config.twitch2K=true;
  window.vetraRender(f);
  const hint=$('subtitle').textContent;
  f.state.kickRoute='busy';window.vetraRender(f);
  const busy=$('subtitle').textContent;
  f.kickModule=false;window.vetraRender(f);
  const regular=$('subtitle').textContent;
  window.vetraRender(previous);
  return hint.includes('через Nym')&&hint.includes('Twitch 2K')&&busy.includes('без Nym')&&!regular.includes('Nym')
 }),'Overview differentiates enabled Kick, occupied port and standard build');
 verify(await page.evaluate(()=>{
  const before=$('duration').textContent;
  if(!clockTimer)return false;
  window.vetraVisibility(false);
  const previous=clone(frame),f=clone(frame);f.state.since-=60000;window.vetraRender(f);
  const paused=!clockTimer&&$('duration').textContent===before;
  window.vetraVisibility(true);
  const resumed=clockTimer&&$('duration').textContent!==before;
  window.vetraRender(previous);
  return paused&&resumed
 }),'Occluded clock pauses and catches up instantly');
 await page.evaluate(()=>{
  const ctx=$('ribbon').getContext('2d'),clear=ctx.clearRect.bind(ctx);
  window.ribbonDraws=0;
  ctx.clearRect=(...args)=>{window.ribbonDraws++;clear(...args)};
 });
 await page.emulateMedia({reducedMotion:'no-preference'});
 await page.waitForFunction(()=>window.ribbonDraws>=3,null,{timeout:5000});
 await page.evaluate(()=>{window.vetraVisibility(false);window.ribbonDraws=0});
 await page.waitForTimeout(300);
 verify(await page.evaluate(()=>!window.ribbonDraws),'Covered window stops ribbon redraws');
 await page.evaluate(()=>window.vetraVisibility(true));
 await page.waitForFunction(()=>window.ribbonDraws>=3,null,{timeout:5000});
 await page.emulateMedia({reducedMotion:'reduce'});
 await page.waitForTimeout(150);
 await page.evaluate(()=>{window.ribbonDraws=0});
 await page.waitForTimeout(300);
 verify(await page.evaluate(()=>!window.ribbonDraws),'Reduced motion uses a still ribbon');
 await show('nav [data-open=log]');
 verify(await page.evaluate(()=>!clockTimer),'No overview timer on other tabs');
 const safe=await page.evaluate(()=>{
  const previous=clone(frame);
  const f=clone(frame);
  f.state.reason='sensitive-detail';
  f.state.network='sensitive-network';
  f.state.config.watch=['secret.example.org'];
  f.state.events.push({time:Date.now(),message:'sensitive-event'});
  f.state.report.checks.unshift({id:'site:secret.example.org',ok:false,issue:'sensitive-detail'});
  f.state.report.checks[1].issue='sensitive-detail';
  f.state.report.checks[1].ok=false;
  window.vetraRender(f);
  const value=publicReport();
  window.vetraRender(previous);
  return value;
 });
 verify(!/sensitive|secret|example\.org|[0-9]+ мс|Проверка интерфейса/.test(safe)&&safe.includes('Профиль ALT2'),'Support report excludes private fields and unknown errors');
 await show('#copyLog');
 verify((await at('dialogText').innerText()).includes('ничего не отправляет'),'Report preview before copy');
 await photo('Support-Report');await page.keyboard.press('Escape');
 await show('nav [data-open=home]');
 await show('#planOpen');
 verify(await at('tryVideo').isEnabled(),'Playback trial available when active');
 verify(await at('applyPlan').isDisabled(),'Saved per-network plan does not dirty settings');
 await show('#auto');
 verify((await at('mainValue').innerText())==='ALT2'&&(await at('videoValue').innerText())==='ALT14','Manual mode starts with learned plan');
 await show('#auto');await page.keyboard.press('Escape');
 verify(!await at('dialog').isVisible()&&await at('home').isVisible(),'Leaving unchanged plan without prompt');
 await show('#scan');verify(await at('dialog').isVisible(),'Confirm manual search');
 await page.keyboard.press('Escape');
 await show('#preferences');
 verify((await at('serviceInfo').innerText()).includes('Полный выход')&&(await at('remove').innerText())==='Удалить данные','Session and reset explained');
 await show('#quit');
 verify(await at('dialog').isVisible()&&(await at('dialogTitle').innerText()).includes('Выключить и выйти?'),'Confirm quit with active session');
 await page.keyboard.press('Escape');
 await show('#remove');
 verify((await at('dialogTitle').innerText()).includes('Сбросить данные Vetra'),'Removal confirmation');
 await page.keyboard.press('Escape');await show('nav [data-open=home]');
 for(const [width,height] of [[635,532],[750,560],[820,604],[1120,900]]){
  await viewport(width,height);
  await page.evaluate(()=>openPage('home',true));
  const tag=width+'x'+height;
  const geometry=await page.evaluate(()=>{
   const a=$('duration').getBoundingClientRect(),b=$('power').getBoundingClientRect();
   const problems=[];
   for (const id of ['title','hero','duration','power','checks','planOpen','probe','scan','result-control','probeNote','preferences']){
    const n=$(id),r=n.getBoundingClientRect();
    if(r.left<0||r.right>innerWidth+1||r.top<0||r.bottom>innerHeight+1||r.height===0)problems.push(id)
   }
   for (const el of document.querySelectorAll('.result')){
    const r=el.getBoundingClientRect(),b=el.querySelector('i').getBoundingClientRect();
    if(el.scrollWidth>el.clientWidth+1||b.height>r.height+1||r.height<24||r.bottom>$('checks').getBoundingClientRect().bottom+1)problems.push(el.id)
   }
   if(a.left<b.right||$('result-control').getBoundingClientRect().bottom>$('probeNote').getBoundingClientRect().top)problems.push('overlap');
   return problems
  });
  verify(!geometry.length,'Home geometry '+tag+' '+geometry.join(' '));
  await testHeader(tag);
  if(width===635||width===820)await photo('Fixture-Active-'+width);
  await show('#planOpen');await show('#auto');await show('#videoPick');
  const box=await at('choices').boundingBox();
  verify(box&&box.x>=0&&box.y>=0&&box.x+box.width<=width&&box.y+box.height<=height,'Listbox fits '+tag);
  await page.keyboard.press('Escape');await show('#auto');await page.keyboard.press('Escape')
 }
 await page.evaluate(()=>{
   const f=clone(frame);Object.assign(f.state,{stage:'preview',trialUntil:Date.now()+90000,current:{main:'general',video:'stream-2'},report:{checks:[]}});window.vetraRender(f)
 });
 for(const width of [635,820]){
   await viewport(width,width===635?532:604);await tick();
   verify(await at('keepTrial').isEnabled()&&await at('probe').isDisabled()&&await at('planOpen').isHidden(),'Trial exclusive controls '+width);
   verify(await page.evaluate(()=>['cancelTrial','nextTrial','keepTrial','trialClock'].every(id=>{
     const n=$(id),r=n.getBoundingClientRect(),p=$('trialPlan').getBoundingClientRect();
     return n.scrollWidth<=n.clientWidth+1&&r.left>=p.left&&r.right<=p.right&&r.bottom<=p.bottom
   })),'Trial geometry '+width);
   if(width===820)await photo('Fixture-Trial');
 }
 await page.evaluate(()=>{const f=clone(frame);f.state.trialUntil=Date.now()-1;window.vetraRender(f)});
 verify(await at('keepTrial').isDisabled()&&await at('nextTrial').isDisabled(),'No stale trial actions');
 await page.evaluate(()=>{const f=clone(frame);Object.assign(f.state,{stage:'scan',attempt:2,total:6});window.vetraRender(f)});
 verify((await at('scan').innerText()).includes('Отменить')&&await at('planOpen').isDisabled()&&await at('probe').isDisabled(),'Cancelable exclusive scan');
 await photo('Fixture-Scan');
 await page.evaluate(()=>{const f=clone(frame);Object.assign(f.state,{stage:'',phase:'paused',reason:'Активен VPN. Жду Wi-Fi или Ethernet.'});window.vetraRender(f)});
 verify((await at('title').innerText()).includes('Пауза')&&!await at('duration').isVisible(),'VPN pause');
 verify(await page.evaluate(()=>!clockTimer),'No overview timer while paused');
 await page.evaluate(()=>{const f=clone(frame);f.repair=true;f.state.phase='failed';window.vetraRender(f)});
 verify((await at('power').innerText()).includes('Восстановить'),'Disconnected service');
 await show('#preferences');
 verify(await at('remove').isVisible()&&await at('repair').isVisible(),'Repair or remove a failed service');
 await viewport(635,532);await photo('Fixture-Service-Error');
 await page.evaluate(()=>openPage('home',true));
 verify(await page.evaluate(()=>getComputedStyle($('home')).animationName==='none'),'Reduced motion');
 verify(errors.length===0,'No page errors '+errors.join('; '));
 verify(network.length===0,'No external web resources');
 await reset();
 return {passed:checks.length,engine:await page.evaluate(()=>navigator.userAgent),checks}
}
