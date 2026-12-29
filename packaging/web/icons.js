'use strict';
// A single 24-point outline grid. Includes Lucide geometries.
const paths={
  send:'<path d="M20.9 3.2 3.4 10.1q-1.6.65 0 1.24l6.58 2.45 2.62 6.89q.55 1.46 1.22-.12l7.46-16.94q.3-.83-.38-.42ZM10 13.8l10.65-10.2"/>',
  game:'<path d="M8.8 5.5h6.4c3.4 0 4.1 1.8 4.8 5.5l1.2 6.2c.45 2.45-2.6 3.5-4 1.6l-2.2-3H9l-2.2 3c-1.4 1.9-4.45.85-4-1.6L4 11c.7-3.7 1.4-5.5 4.8-5.5Z"/><path d="M6.5 10.6h4m-2-2v4m6.3-1.1h.1m2.1-2.1h.1"/>',
  live:'<path d="M7.6 7.5a6.4 6.4 0 0 0 0 9m8.8-9a6.4 6.4 0 0 1 0 9M4.6 4.6a10.5 10.5 0 0 0 0 14.8M19.4 4.6a10.5 10.5 0 0 1 0 14.8"/><circle cx="12" cy="12" r="2" fill="currentColor"/>',
  places:'<rect x="7" y="3" width="14" height="14" rx="3"/><path d="m8 15 3.6-3.6 3.2 2.9 2.9-3L21 14M3 7v11a3 3 0 0 0 3 3h11"/><circle cx="15.8" cy="7.5" r="1"/>',
  gateway:'<path d="M8 6 2 12l6 6m8-12 6 6-6 6M14 4l-4 16"/>',
  sun:'<circle cx="12" cy="12" r="4"/><path d="M12 2v2m0 16v2M4.93 4.93l1.42 1.42m11.3 11.3 1.42 1.42M2 12h2m16 0h2M4.93 19.07l1.42-1.42m11.3-11.3 1.42-1.42"/>',
  moon:'<path d="M20.9 12.5a9 9 0 1 1-9.4-9.4c.46-.02.67.56.38.93a6 6 0 0 0 8.12 8.12c.37-.3.92-.1.9.35Z"/>',
  sliders:'<path d="M3 7h3m5 0h10M3 17h10m5 0h3"/><circle cx="8.5" cy="7" r="2.5"/><circle cx="15.5" cy="17" r="2.5"/>',
  power:'<path d="M12 2v10M5.9 5.9a8.6 8.6 0 1 0 12.2 0"/>',
  refresh:'<path d="M3.3 9a9 9 0 0 1 15-3.3L21 8.5m0-5v5h-5m4.7 6.5a9 9 0 0 1-15 3.3L3 15.5m0 5v-5h5"/>',
  info:'<circle cx="12" cy="12" r="9"/><path d="M12 16v-4m0-4h.01"/>',
  globe:'<circle cx="12" cy="12" r="9.5"/><ellipse cx="12" cy="12" rx="4" ry="9.5"/><path d="M2.5 12h19"/>',
  image:'<rect x="3" y="3" width="18" height="18" rx="4"/><path d="m3.7 18 5-5 3.6 3.2 3.9-4.3 4.8 4.7"/><circle cx="9" cy="8" r="1.5"/>',
  video:'<rect x="2.5" y="4.5" width="19" height="15" rx="4"/><path d="m10 9 5 3-5 3z"/>',
  media:'<path d="m20 11-8.2 8.2a5.8 5.8 0 0 1-8.2-8.3l7.8-7.7a4 4 0 1 1 5.7 5.7l-7.6 7.6a2 2 0 0 1-2.8-2.8l7.2-7.2"/>',
  youtube:'<path fill="currentColor" stroke="none" fill-rule="evenodd" d="M12 4.3c3.2 0 7.5.1 8.9 1s1.6 4.2 1.6 6.7-.2 5.8-1.6 6.7-5.7 1-8.9 1-7.5-.1-8.9-1S1.5 14.5 1.5 12 1.7 6.2 3.1 5.3s5.7-1 8.9-1Zm-2.1 4.2v7l6.3-3.5Z"/>',
  discord:'<path fill="currentColor" stroke="none" fill-rule="evenodd" d="M6 4.8q2.2-.9 3.3-1.1l.85 1.58q1.85-.24 3.7 0l.85-1.58q2.07.38 4.7 1.75 3.4 5.1 3.25 11.35-2.4 2.12-6.12 3.23l-1.3-2.1 1.75-.91-.5-.45a12.88 12.88 0 0 1-8.96 0l-.5.45 1.75.91-1.3 2.1Q3.75 18.92 1.35 16.8 1.2 10.55 4.6 5.45Zm2.45 5.17c-2.62 0-2.62 4.75 0 4.75s2.62-4.75 0-4.75Zm7.1 0c-2.62 0-2.62 4.75 0 4.75s2.62-4.75 0-4.75Z"/>',
  spark:'<path d="m12 2 2.2 7.8L22 12l-7.8 2.2L12 22l-2.2-7.8L2 12l7.8-2.2Z"/><path d="M20 2v4m-2-2h4"/>',
  left:'<path d="m15 18-6-6 6-6"/>',right:'<path d="m9 18 6-6-6-6"/>',down:'<path d="m6 9 6 6 6-6"/>',
  plus:'<path d="M12 5v14M5 12h14"/>',x:'<path d="m6 6 12 12M6 18 18 6"/>',ok:'<path d="m5 12 4 4L19 6"/>',
  copy:'<rect width="13" height="13" x="8" y="8" rx="3"/><path d="M4.5 16A2.5 2.5 0 0 1 2 13.5v-9A2.5 2.5 0 0 1 4.5 2h9A2.5 2.5 0 0 1 16 4.5"/>',
  search:'<circle cx="10.6" cy="10.6" r="7"/><path d="m16 16 5 5"/>',
  layers:'<path d="m12 3 10 5-10 5L2 8zm-10 9 10 5 10-5M2 16l10 5 10-5"/>',
  list:'<path d="M9 5h12M9 12h12M9 19h12M3 5h1m-1 7h1m-1 7h1"/>',
  clock:'<circle cx="12" cy="12" r="9.5"/><path d="M12 6v6l4 2"/>'
};
function icon(el,key) {
  if(!el || !Object.hasOwn(paths,key))return;
  el.innerHTML='<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">'+paths[key]+'</svg>';
}
document.querySelectorAll('[data-icon]').forEach(node=>icon(node,node.dataset.icon));
