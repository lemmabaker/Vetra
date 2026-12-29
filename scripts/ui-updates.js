async page => {
  // Synthetic native responses only. This harness never contacts GitHub,
  // opens Keychain or installs anything.
  const root='http://127.0.0.1:18744', checks=[], errors=[], network=[];
  const data=await (await page.request.post(root+'/bridge',{
    headers:{Origin:root,'Content-Type':'application/json'},data:{op:'ready'}
  })).json();
  const expect=(value,message)=>{if(!value)throw Error(message);checks.push(message)};
  const at=id=>page.locator('#'+id);
  const mark=async name=>{await page.waitForTimeout(100);await page.screenshot({path:name+'.png'})};
  const action=async (id,op,value)=>{
    await at(id).click({timeout:2000});
    const message=await page.evaluate(()=>window.sentQA.at(-1));
    expect(JSON.stringify(message)===JSON.stringify({op:'update-'+op,...(value?{value}:{})}),'Local command '+id);
  };
  const show=async update=>page.evaluate(u=>{
    window.vetraRender({...frame,update:{current:frame.state.version,...u}});
  },update);
  page.on('pageerror',err=>errors.push(err.message));
  page.on('request',req=>{if(/^https?:/.test(req.url())&&!req.url().startsWith(root+'/'))network.push(req.url())});
  await page.addInitScript(seed=>{
    window.sentQA=[];
    window.webkit={messageHandlers:{vetraHeader:{postMessage:()=>{}},vetra:{postMessage:msg=>{
      const cmd=JSON.parse(msg);
      if(cmd.op==='ready')window.vetraRender(seed);
      else window.sentQA.push(cmd);
    }}}};
  },data);
  await page.setViewportSize({width:820,height:604});
  await page.emulateMedia({colorScheme:'dark',reducedMotion:'reduce'});
  await page.goto(root+'/');
  await page.waitForFunction(()=>!!window.vetraRender&&!!frame);
  await at('preferences').click();
  await page.emulateMedia({colorScheme:'light',reducedMotion:'reduce'});
  await page.evaluate(()=>document.fonts.ready);
  await mark('Update-Public');
  await page.emulateMedia({colorScheme:'dark',reducedMotion:'reduce'});
  expect(await at('updateCheck').isVisible() && (await at('updateAuto').getAttribute('aria-checked'))==='false','Private-by-default setup');
  expect(await page.locator('#updateAccess,#githubConnect,#githubForget,#updateRow input').count()===0&&!await at('updateDownload').isVisible(),'No credentials in the initial form');
  await at('updateCheck').hover();
  await at('updateCheck').focus();
  await page.keyboard.press('Enter');
  expect(await page.evaluate(()=>window.sentQA.at(-1)?.op==='update-check'),'Keyboard check');
  await show({phase:'checking'});
  expect(await at('updateCheck').isDisabled()&&await at('updateAuto').isDisabled()&&!await at('updateDownload').isVisible(),'Checking cannot start download');
  await show({message:'Выпуск Vetra на GitHub недоступен. Повторите проверку позже.'});
  expect(await page.locator('#settings input,#githubConnect,#githubForget').count()===0,'No access form on errors');
  expect(!await at('updateCheck').isDisabled()&&!await at('updateDownload').isVisible(),'Retry remains available');
  const current={automatic:true,checked:Math.floor(Date.now()/1000)};
  await show(current);
  expect((await at('updateInfo').innerText()).includes('Новых версий нет'),'Time of last check');
  await action('updateAuto','auto','off');
  await show({});
  await action('updateAuto','auto','on');
  const offer={...current,latest:'1.12.0'};
  await show(offer);
  await mark('Update-Offer');
  expect(await at('updateDownload').isVisible()&&!await at('updateInstall').isVisible(),'Offer requires a download click');
  expect(await at('preferences').getAttribute('data-update')==='true','Badge on preferences');
  expect(await page.evaluate(()=>!window.sentQA.some(x=>x.op==='update-download'||x.op==='update-install')),'No implicit download or installation');
  await action('updateDownload','download');
  await show({...offer,phase:'downloading',percent:38});
  expect((await at('updateInfo').innerText()).includes('38%')&&await at('remove').isDisabled()&&await at('updateCheck').isDisabled(),'Progress and protected settings');
  await action('updateCancel','cancel');
  await show({...offer,message:'Подлинность обновления не подтверждена. Установка отменена.'});
  expect(!await at('updateInstall').isVisible(),'No install action after verification failure');
  await show({...offer,phase:'ready'});
  await action('updateInstall','install');
  await show({...offer,phase:'installing'});
  expect(await at('quit').isDisabled()&&await at('updateCheck').isDisabled(),'No quit during installation');
  await page.emulateMedia({colorScheme:'light',reducedMotion:'reduce'});
  for(const [width,height] of [[635,532],[750,560],[820,604],[1120,900]]){
    await page.setViewportSize({width,height});
    await show({...offer,phase:'ready'});
    const fits=await page.evaluate(()=>{
      const visible=e=>e.getBoundingClientRect().width>0;
      const row=$('updateRow'),btn=$('updateInstall').getBoundingClientRect();
      return [...$('settings').querySelectorAll('button,.option,.scroller,.title-row')].filter(visible)
        .every(e=>e.scrollWidth<=e.clientWidth+1)&&row.querySelector('p').getBoundingClientRect().right<=btn.left&&
        btn.right<=$('updateAuto').getBoundingClientRect().left;
    });
    expect(fits,'Update layout '+width+'×'+height);
    if(width===635||width===820)await mark('Update-Ready-'+width);
  }
  expect(network.length===0&&errors.length===0,'Only local resources and no JS errors');
  return {passed:checks.length,checks};
}
