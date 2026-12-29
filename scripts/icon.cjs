#!/usr/bin/env node
// Optional rebuild of the original artwork. npm install @resvg/resvg-js@2.6.2
const {Resvg}=require('@resvg/resvg-js');
const fs=require('node:fs'),path=require('node:path');
const base=path.resolve(__dirname,'..','packaging');
const svg=fs.readFileSync(path.join(base,'Icon.svg'));
const outputs=new Map();
function png(size){
  if(!outputs.has(size)){
    const image=new Resvg(svg,{fitTo:{mode:'width',value:size}}).render();
    outputs.set(size,image.asPng());
  }
  return outputs.get(size)
}
function chunk(type,data){
  const header=Buffer.alloc(8);
  header.write(type,0,'ascii');header.writeUInt32BE(data.length+8,4);
  return Buffer.concat([header,data])
}
// On macOS 27 the system icon service can misread icp4/5/6 even though
// NSImage decodes those PNGs correctly. Let it downsample ic11 (32 px)
// for 16 px and use ic12 (64 px) instead of duplicate low-res entries.
const entries={ic07:128,ic08:256,ic09:512,ic10:1024,ic11:32,ic12:64,ic13:256,ic14:512};
const payload=Buffer.concat(Object.keys(entries).map(id=>chunk(id,png(entries[id]))));
fs.writeFileSync(path.join(base,'Vetra.icns'),chunk('icns',payload));
// The guide and app use the same rendered asset. The menu is an
// unframed template, with a separate native representation per scale.
fs.writeFileSync(path.resolve(base,'../docs/guide-assets/icon.png'),png(128));
const menu=fs.readFileSync(path.join(base,'MenuLogo.svg'));
const assets=path.resolve(base,'../cmd/vetra/assets');
fs.mkdirSync(assets,{recursive:true});
for(const scale of [1,2]){
  const image=new Resvg(menu,{fitTo:{mode:'zoom',value:scale}}).render();
  if(image.width!==20*scale||image.height!==18*scale)throw Error('wrong status logo size');
  fs.writeFileSync(path.join(assets,scale===1?'MenuLogo.png':'MenuLogo@2x.png'),image.asPng());
}
if(process.argv[2])for(const size of [16,32,64,128,256,512,1024]){
  fs.writeFileSync(path.join(process.argv[2],'Icon-'+size+'.png'),png(size));
}
