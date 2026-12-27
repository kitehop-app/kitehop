const paths = {
  message: 'M20 12a8 8 0 0 1-8 8H4l1.4-4.2A8 8 0 1 1 20 12ZM9 10h6m-6 4h4',
  archive: 'M3 5h18v4H3zM5 9v11h14V9m-9 4h4',
  laptop: 'M5 16V5h14v11M2 17h20l-2 2H4z',
  plus: 'M12 5v14M5 12h14',
  attach: 'm20 11-8.5 8.5a5.5 5.5 0 0 1-7.8-7.8L13 2.4a3.8 3.8 0 0 1 5.4 5.4l-9.3 9.3a2 2 0 0 1-2.8-2.8l8.2-8.2',
  file: 'M5 3h9l5 5v13H5zM14 3v6h5M9 13h6m-6 4h4',
  save: 'M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5',
  send: 'M3 3 22 12 3 21 6 12zM6 12h9',
  menu: 'M3 6h18M3 12h18M3 18h18',
  down: 'M12 4v15m-7-7 7 7 7-7',
  close: 'M6 6l12 12M6 18 18 6',
  copy: 'M9 9h11v12H9zM5 16H3V3h11v2',
  trash: 'M4 6h16M9 6V3h6v3M6 6l1 15h10l1-15m-8 4v7m4-7v7',
  check: 'm4 12 5 5L20 6',
  bell: 'M5 11a7 7 0 0 1 14 0c0 4 2 4 2 6H3c0-2 2-2 2-6ZM10 20a2.5 2.5 0 0 0 4 0M12 2v2',
  lock: 'M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3M12 14v3',
  globe: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM3 12h18m-9-9c5 5 5 13 0 18-5-5-5-13 0-18Z',
  search: 'M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Zm-2 5 6 6',
  next: 'm9 6 6 6-6 6',
  link: 'm9 15 6-6M8 9l-3 3a5 5 0 0 0 7 7l3-3m-6-1 6-6m-6-1 3-3a5 5 0 0 1 7 7l-3 3',
}
export function Icon({name, size=19}: {name: keyof typeof paths, size?: number}) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" strokeLinecap="round" aria-hidden="true"><path d={paths[name]}/></svg>
}

function Fold() {
  return <g>
    <path fill="var(--kite,#15ad86)" d="M2 10 24 1 31 20 9 29z"/>
    <path fill="var(--kite-left,#06715e)" d="M2 10 17 13 9 29z"/>
    <path fill="var(--kite-top,#82dfb1)" d="M2 10 24 1 17 13z"/>
    <path fill="var(--kite-right,#11a683)" d="M17 13 24 1 31 20z"/>
    <path fill="var(--kite-base,#0c886f)" d="M17 13 31 20 9 29z"/>
  </g>
}
export function Logo() {
  return <svg width="35" height="37" viewBox="0 0 33 35" aria-hidden="true">
    <path d="M10 28Q7 36 1 32" stroke="var(--kite-tail,#108c72)" strokeWidth="2" strokeLinecap="round" fill="none"/><Fold/>
  </svg>
}
export function Illustration() {
  return <svg className="illustration" width="258" height="148" viewBox="0 0 258 148" fill="none" aria-hidden="true">
    <circle cx="137" cy="74" r="70" fill="var(--wash)"/>
    <path d="M33 113c24-36 65-24 55-6-10 17-43-10-26-27s47-5 64-26" stroke="var(--accent)" strokeWidth="1.7" strokeDasharray="4 6" strokeLinecap="round"/>
    <g transform="translate(105 5) scale(2.5)"><Fold/></g>
    <path d="M128 76c-6 21 26 7 23 26s-32 6-32 23 56 9 69-4" stroke="var(--accent)" strokeWidth="2.6" strokeLinecap="round"/>
    <path d="m140 91-3-8 7 4 7-5-1 10-6-4zm-10 24-7-9 10 2 6-6 2 9-8-2z" fill="var(--kite-bow,#4cb895)"/>
    <g stroke="var(--accent)" strokeWidth="2" strokeLinecap="round">
      <path d="M74 28v13m-6.5-6.5h13m119 21v9m-4.5-4.5h9m-8 43v6m-3-3h6"/>
      <circle cx="92" cy="63" r="2"/><circle cx="171" cy="90" r="2.8"/>
    </g>
  </svg>
}
