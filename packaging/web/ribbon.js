'use strict';
// A sampled, folded sheet. The geometry is decorative. Measurements only appear
// as numbers after a real check, never as simulated network history.
const ribbon = (()=>{
  const canvas=document.getElementById('ribbon'),ctx=canvas.getContext('2d',{alpha:true});
  const copy=document.getElementById('subtitle');
  const labelRange=document.createRange();
  let safeRight=0,safeBottom=0,previousCopy='';
  function textBounds(){
    labelRange.selectNodeContents(copy);
    const viewport=canvas.getBoundingClientRect(),label=labelRange.getBoundingClientRect();
    safeRight=Math.max(0,label.right-viewport.left)+5;
    safeBottom=Math.max(0,label.bottom-viewport.top)+4;
  }
  const reduced=matchMedia('(prefers-reduced-motion: reduce)');
  let phase='off',theme='dark',run=0,wake=0,previous=0,elapsed=0,visible=false;
  const palettes={
    dark:[[150,136,237],[195,203,255],[240,237,255]],
    day:[[90,81,161],[126,125,203],[255,255,255]],
    on:[[96,145,223],[126,213,233],[231,251,255]],
    dayon:[[55,120,166],[90,172,212],[251,255,255]],
    warm:[[224,151,108],[254,187,154],[255,238,199]]
  };
  const colorCSS = new Map(Object.values(palettes).flat().map(rgb=>[rgb,Array.from({length:101},(_,i)=>"rgba("+rgb.join(",")+","+i/100+")")]));
  const clamp=x=>Math.max(0,Math.min(1,x));
  function draw(){
    const w=canvas.clientWidth,h=canvas.clientHeight,r=Math.min(devicePixelRatio||1,2.25);
    if(w<2||h<2)return;
    const W=Math.round(w*r),H=Math.round(h*r);
    if(canvas.width!==W||canvas.height!==H){canvas.width=W;canvas.height=H}
    ctx.setTransform(r,0,0,r,0,0);
    ctx.clearRect(0,0,w,h);
    const live=phase==='active'||phase==='scan';
    const warm=phase==='failed'||phase==='paused';
    const day=theme==='light';
    const p=warm?palettes.warm:live?(day?palettes.dayon:palettes.on):day?palettes.day:palettes.dark;
    const time=reduced.matches?0:elapsed*(phase==='scan'?.0011:.00041);
    const cols=Math.round(w/4.55),rows=Math.max(29,Math.min(52,Math.round(h/9)));
    const scale=Math.min(1.22,Math.max(.84,w/400));
    for(let j=0;j<=rows;j++){
      const v=j/rows,t=v*2-1;
      const back=.5+.5*Math.cos(t*2.7+.9);
      const depth=.34+.66*back;
      const alpha=clamp(1.05-Math.pow(Math.abs(t),3)*.84);
      for(let i=-1;i<=cols*1.09;i++){
        const s=i/cols;
        const u=s+.045*Math.sin(s*5.4-t*1.3+time)*t;
        if(u>1.02||u<-.02)continue;
        const curve=.735-.105*u+.125*Math.sin(u*6.7-1.6+t*.36+time*.53)
             -.21*Math.exp(-Math.pow((u-.92+.03*Math.sin(time)+.035*t)/.245,2));
        const wave=curve+
             t*(.115+.125*Math.cos(u*6.35-1.3+time*.72))+
             .063*Math.sin(3.05*t+u*5-1.1+time*.56)+
             .04*t*Math.cos(u*9+time);
        const x=u*w,y=wave*h;
        const fade=clamp((u-.01)*1.95)*clamp((wave-.26+u*.19)*4.3)*clamp((wave-.23+Math.max(0,u-.69)*.42)*6);
        const highlight=Math.pow(clamp(.5+.5*Math.sin(9*u+t*1.35-.36+time)),3);
        const band=Math.exp(-Math.pow((t-.52*Math.sin(4.3*u-1+time*.35))/.37,2));
        const luminosity=clamp(.19+.52*band+.31*highlight+.31*back);
        const size=scale*(.44+.58*luminosity+.25*depth+.08*Math.sin(6*u+time))*Math.sqrt(fade);
        const clear=clamp(Math.max((x-safeRight)/40,(y-safeBottom)/29));
        const a=clamp((.26+.73*luminosity)*fade*alpha*(day?.88:.93)*clear);
        if(a<.03||size<.22)continue;
        const color=luminosity>.86?p[2]:luminosity>.56?p[1]:p[0];
        ctx.fillStyle=colorCSS.get(color)[Math.round(a*100)];
        ctx.beginPath();ctx.arc(x,y,size,0,Math.PI*2);ctx.fill();
      }
    }
  }
  // Aim for ~15 fps without waking WebKit for every 60/120 Hz display tick.
  function schedule(){
    const wait=Math.max(0,previous+60-performance.now());
    wake=setTimeout(()=>{wake=0;run=requestAnimationFrame(frame)},wait);
  }
  function frame(t){
    run=0;elapsed+=Math.min(100,t-previous);previous=t;draw();schedule();
  }
  function sync(){
    if(wake)clearTimeout(wake);
    if(run)cancelAnimationFrame(run);
    wake=run=0;
    if(!visible)return;
    previous=performance.now();textBounds();draw();
    if(!reduced.matches&&['active','scan','starting'].includes(phase))schedule();
  }
  const obs=new ResizeObserver(()=>{if(visible){textBounds();draw()}});obs.observe(canvas);obs.observe(copy);
  reduced.addEventListener('change',sync);
  return function(state,mode,isVisible){
    if(state===phase&&mode===theme&&visible===isVisible&&previousCopy===copy.textContent)return;
    previousCopy=copy.textContent;
    phase=state;theme=mode;visible=isVisible;sync();
  };
})();
