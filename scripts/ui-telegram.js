async page => {
  // Synthetic native bridge. Never start a tunnel, read live settings, open
  // Telegram, use the clipboard or request a real SSH password in this test.
  const root='http://127.0.0.1:18744',checks=[],errors=[],external=[];
  const seed=await (await page.request.post(root+'/bridge',{
    headers:{'Content-Type':'application/json','Origin':root},data:{op:'ready'}
  })).json();
  const server={host:'vps.example.com',port:2200,user:'test_relay',method:'key',localPort:17891};
  const expect=(value,message)=>{if(!value)throw Error(message);checks.push(message)};
  const at=id=>page.locator('#'+id),click=id=>at(id).click({timeout:2000});
  const sent=()=>page.evaluate(()=>window.sentQA.at(-1));
  const present=async (telegram={phase:'off'},busy='')=>page.evaluate(({telegram,busy})=>{
    window.vetraRender({...frame,telegram,busy,error:'',notice:''})
  },{telegram,busy});
  const shot=async label=>{await page.waitForTimeout(125);await page.screenshot({path:label+'.png'})};
  const fits=async label=>{
    await page.evaluate(()=>document.fonts.ready);
    const bad=await page.evaluate(()=>[...document.querySelectorAll(
      '#telegram,#tgStatus,.tg-route,.tg-modes,.tg-modes button,.tg-fields,.tg-actions,.tg-method,.tg-controls,.tg-card button,nav,nav button,[data-auth]'
    )].filter(e=>e.clientHeight>0&&(e.scrollWidth>e.clientWidth+1||e.scrollHeight>e.clientHeight+1))
      .map(e=>e.id||e.className));
    expect(!bad.length,'No overflow '+label+' '+bad.join(','));
    expect(await page.evaluate(()=>document.getElementById('tgForm').scrollWidth<=
      document.getElementById('tgForm').clientWidth),'No horizontal scrolling '+label);
  };
  page.setDefaultTimeout(4000);
  page.on('pageerror',err=>errors.push(err.message));
  page.on('request',req=>{if(/^https?:/.test(req.url())&&!req.url().startsWith(root+'/'))external.push(req.url())});
  await page.addInitScript(seed=>{
    window.sentQA=[];
    window.webkit={messageHandlers:{vetraHeader:{postMessage:()=>{}},vetra:{postMessage:msg=>{
      const x=JSON.parse(msg);
      if(x.op==='ready'){queueMicrotask(()=>window.vetraRender(seed));return}
      window.sentQA.push(x);
    }}}};
  },seed);
  await page.emulateMedia({colorScheme:'dark',reducedMotion:'reduce'});
  await page.setViewportSize({width:820,height:604});
  await page.goto(root);await page.waitForFunction(()=>frame?.state);
  await click('tgTab');await present();
  expect(await at('telegram').isVisible()&&await at('tgTab').getAttribute('aria-current')==='page','Telegram tab');
  expect(await at('tgOpen').isDisabled()&&!await at('tgManual').isVisible(),'No link when offline');
  expect(await at('tgLocalPane').isVisible()&&!await at('tgHost').isVisible()&&
    await at('tgModeLocal').getAttribute('aria-pressed')==='true','First run needs no VPS');
  const presentLocal=async(localTelegram={phase:'off'},telegram={phase:'off'},busy='')=>page.evaluate(({localTelegram,telegram,busy})=>{
    window.vetraRender({...frame,localTelegram,telegram,busy,error:'',notice:''})
  },{localTelegram,telegram,busy});
  await fits('local default');await shot('Local-Dark');
  await click('tgHelp');
  expect((await at('dialogText').textContent()).includes('WebSocket')&&(await at('dialogText').textContent()).includes('IP'),'Local help and scope');
  await page.keyboard.press('Escape');
  await at('tgLocalStart').focus();await page.keyboard.press('Space');
  expect(JSON.stringify(await sent())===JSON.stringify({op:'telegram-local-start'}),'Native start without credentials');
  const local={phase:'online',port:1443,saved:true,used:false};
  await presentLocal(local);
  expect(await at('tgLocalStop').isVisible()&&await at('tgOpen').isEnabled()&&
    await at('tgLocalPort').textContent()==='1443'&&await at('tgManual').textContent()==='Параметры MTProto','Local endpoint ready');
  expect((await at('tgState').textContent()).includes('готов')&&!await at('tgLocalForget').isVisible(),'Listening is distinct from verified traffic');
  for(const [id,op] of [['tgOpen','telegram-local-open'],['tgManual','telegram-local-details']]){
    await click(id);expect(JSON.stringify(await sent())===JSON.stringify({op}),'Local native only '+op);await presentLocal(local);
  }
  await presentLocal({...local,used:true,transport:'wss'},{phase:'online',server});
  expect((await at('tgState').textContent()).includes('WebSocket'),'Successful WSS status');
  await shot('Local-Connected');
  await presentLocal({...local,used:true,partial:true,transport:'wss'},{phase:'online',server});
  expect(await at('tgTitle').textContent()==='Частичный доступ'&&await at('tgOpen').isEnabled(),'Partial DC availability keeps controls');
  await presentLocal({...local,used:true,transport:'wss'},{phase:'online',server});
  expect(await at('tgTitle').textContent()==='Связь установлена','Status recovers on success');
  await at('tgModeVPS').focus();await page.keyboard.press('Enter');
  expect(await at('tgStop').isVisible()&&await at('tgManual').textContent()==='Параметры SOCKS5','Existing SSH still available');
  await click('tgModeLocal');
  expect((await sent()).op==='telegram-local-details','Switching mode sends no command');
  await presentLocal(local,{phase:'off'},'check');
  expect(await at('tgLocalStop').isDisabled()&&await at('tgOpen').isDisabled(),'Local busy lock');
  await presentLocal(local);await click('tgLocalStop');
  expect((await sent()).op==='telegram-local-stop','Local stop independent of SSH');
  await presentLocal({...local,phase:'off'});await click('tgLocalForget');
  await page.keyboard.press('Escape');
  expect((await sent()).op==='telegram-local-stop','Reset cancellation');
  await click('tgLocalForget');await page.locator('#dialogButtons button').last().click();
  expect((await sent()).op==='telegram-local-forget','Reset after confirmation');
  for(const [w,h,theme] of [[635,532,'light'],[700,570,'dark'],[1120,900,'dark']]){
    await page.setViewportSize({width:w,height:h});await page.emulateMedia({colorScheme:theme,reducedMotion:'reduce'});
    for(const state of [{phase:'off'},local,{...local,used:true,transport:'tcp'},{...local,used:true,partial:true},
      {...local,reason:'Telegram не ответил. Клиент может повторить подключение или выбрать свой VPS.'},
      {...local,phase:'failed',reason:'Не удалось открыть локальный порт. Освободите его или сбросьте параметры прокси.'}]){
      await presentLocal(state);await fits(w+' local '+state.phase);
      expect(await page.evaluate(()=>$('tgForm').scrollHeight<=$('tgForm').clientHeight+1),'Local form fits '+w+' '+state.phase);
      if(w===635 && state===local)await shot('Local-Light');
    }
  }
  await page.setViewportSize({width:820,height:604});await page.emulateMedia({colorScheme:'dark',reducedMotion:'reduce'});
  await presentLocal();await click('tgModeVPS');await page.evaluate(()=>window.sentQA.length=0);
  expect(!await at('tgForget').isVisible()&&await at('tgPort').inputValue()==='22'&&await at('tgLocal').inputValue()==='17890','Clean defaults');
  expect(await page.evaluate(()=>[...document.querySelectorAll('#tgForm input')].length===4&&
    [...document.querySelectorAll('#tgForm input')].every(e=>e.labels.length&&e.type==='text'&&e.autocomplete==='off')),
    'All fields labelled, SSH secret absent, autofill off');
  expect(!await at('tgForgetPassword').isVisible()&&(await at('tgHintText').textContent()).includes('Связке ключей'),'Opt-in storage explained');
  await fits('default');await shot('Telegram-Dark');
  await click('tgHelp');
  expect(await at('dialog').isVisible()&&(await at('dialogText').textContent()).includes('UDP'),'Help explains scope');
  expect((await at('dialogText').textContent()).includes('перед выходом'),'Help explains resume');
  await page.keyboard.press('Escape');
  await at('tgHost').hover();
  await click('tgConnect');
  expect(await page.evaluate(()=>document.activeElement.id==='tgHost'&&getComputedStyle(document.activeElement).outlineStyle!=='none'),
    'Invalid host gets focus');
  const invalid=async(id,value)=>{
    await at(id).fill(value);await click('tgConnect');
    expect(await at(id).getAttribute('aria-invalid')==='true'&&await at('tgError').isVisible()&&!await sent(),'Reject '+id+' '+value);
  };
  for(const name of ['ssh://server.example','user@host','vps..example','vps.example:22','-x.example','host name.example'])await invalid('tgHost',name);
  await at('tgHost').fill(server.host);
  await page.keyboard.press('Tab');expect(await page.evaluate(()=>document.activeElement.id==='tgPort'),'Keyboard order');
  for(const v of ['0','1.5','65536'])await invalid('tgPort',v);
  await at('tgPort').fill(String(server.port));await invalid('tgUser','-flag');await invalid('tgUser','two words');
  await at('tgUser').fill(server.user);await invalid('tgLocal','80');
  await at('tgLocal').fill(String(server.localPort));
  for (const method of ['agent','password','key']){
    const option=page.locator('[data-auth="'+method+'"]');
    await option.focus();await page.keyboard.press('Space');
    expect(await option.getAttribute('aria-pressed')==='true'&&await page.locator('[data-auth][aria-pressed=true]').count()===1,'Select '+method);
  }
  await present();
  expect(JSON.stringify(await page.evaluate(()=>tgRead()))===JSON.stringify(server),'Poll preserves draft');
  await at('tgUser').press('Enter');
  expect(JSON.stringify(await sent())===JSON.stringify({op:'telegram-start',telegram:server}),'Start sends only allowlisted fields');
  await present({phase:'connecting'});
  expect(await at('tgHost').isDisabled()&&await at('tgOpen').isDisabled()&&await at('tgStop').isEnabled(),'Cancel during connection');
  await click('tgStop');expect((await sent()).op==='telegram-stop','Cancel command');
  const reason='Ключ VPS изменился. Вход заблокирован. Сверьте новый отпечаток с владельцем сервера, прежде чем забыть прежний.';
  await present({phase:'failed',reason});
  expect(await at('tgDescription').textContent()===reason&&await at('tgConnect').isEnabled(),'Safe reason and retry');
  await present({phase:'online',server});await shot('Telegram-Ready');
  expect(await at('tgOpen').isEnabled()&&await at('tgManual').isVisible()&&!await at('tgForget').isVisible(),'Healthy proxy actions');
  for(const [id,op] of [['tgOpen','telegram-open'],['tgManual','telegram-details']]){
    await click(id);expect(JSON.stringify(await sent())===JSON.stringify({op}),'Native-only '+op);
    await present({phase:'online',server});
  }
  await present({phase:'online',server,used:true});
  expect((await at('tgState').textContent()).includes('работает'),'Successful client connection');
  await page.click('[data-open="log"]');await click('copyLog');
  const report=await at('dialogText').textContent();
  expect(![server.host,server.user,String(server.localPort)].some(s=>report.includes(s)),'Report excludes VPS details');
  await page.keyboard.press('Escape');await click('tgTab');
  await present({phase:'online',server},'check');
  expect(await at('tgOpen').isDisabled()&&await at('tgStop').isDisabled(),'Busy lock');
  await present({phase:'retrying',server});
  expect(await at('tgOpen').isDisabled()&&await at('tgStop').isEnabled(),'Reconnect has no link');
  await click('tgStop');await present({phase:'off',server});
  await at('tgHost').fill('other.example.org');await click('tgConnect');
  expect(await at('dialog').isVisible(),'Changing profile requires confirmation');
  await page.keyboard.press('Escape');
  await present({phase:'online',server});
  expect(await at('tgHost').inputValue()===server.host,'Menu reconnect reflects verified server');
  await present({phase:'off',server});await click('tgForget');
  await page.keyboard.press('Escape');
  expect((await sent()).op==='telegram-stop','Cancel forget');
  await click('tgForget');await page.locator('#dialogButtons button').last().click();
  expect((await sent()).op==='telegram-forget','Forget after consent');
  await present();expect(await at('tgHost').inputValue()===''&&await at('tgUser').inputValue()==='','Forget clears fields');
  const stored={phase:'online',server:{...server,method:'password'},remembered:true,used:true};
  await present(stored);
  expect(await at('tgForgetPassword').isEnabled()&&(await at('tgHintText').textContent()).includes('восстановит'),'Remembered online state');
  await shot('Telegram-Remembered');
  await present(stored,'check');
  expect(await at('tgForgetPassword').isDisabled(),'Busy protects Keychain');
  await present({...stored,phase:'off'});
  expect((await at('tgHintText').textContent()).includes('Связке ключей'),'Manual stop retains credential');
  await at('tgUser').fill('other');
  expect(!await at('tgForgetPassword').isVisible(),'Draft does not inherit password');
  await at('tgUser').fill(server.user);
  await page.click('[data-auth="agent"]');await click('tgConnect');
  expect((await at('dialogText').textContent()).includes('прежний пароль'),'Changing method confirms removal');
  await page.keyboard.press('Escape');await page.click('[data-auth="password"]');
  await click('tgForgetPassword');await page.keyboard.press('Escape');
  expect((await sent()).op==='telegram-forget','Escape cancels credential deletion');
  await at('tgForgetPassword').focus();await page.keyboard.press('Enter');
  expect((await at('dialogText').textContent()).includes('отключит прокси'),'Forget confirmation explains effects');
  await page.locator('#dialogButtons button').last().click();
  expect(JSON.stringify(await sent())===JSON.stringify({op:'telegram-forget-password'}),'Forget does not transmit credentials');
  await present({...stored,phase:'off',remembered:false});
  expect(!await at('tgForgetPassword').isVisible()&&(await at('tgHost').inputValue())===server.host,'Forget keeps profile');
  for(const [width,height,theme] of [[635,532,'light'],[700,570,'dark'],[760,604,'light'],[1120,900,'dark']]){
    await page.setViewportSize({width,height});await page.emulateMedia({colorScheme:theme,reducedMotion:'reduce'});
    await present(stored);await fits(width+' remembered');
    if(width===635)await shot('Telegram-Remembered-Light');
    for(const phase of ['off','connecting','online','retrying','failed']){
      await present({phase,reason,server:phase==='off'?null:server});
      await fits(width+' '+phase);
      if(width===635&&phase==='off')await shot('Telegram-Light');
      if(width===635&&phase==='failed')await shot('Telegram-Failed');
      if(width===1120&&phase==='online')await shot('Telegram-Large');
    }
  }
  expect(!errors.length,'No script errors '+errors.join(' '));
  expect(!external.length,'Only local resources');
  return {passed:checks.length,checks};
}
