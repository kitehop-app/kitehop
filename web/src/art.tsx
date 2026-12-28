const paths = {
  inbox:'M4 5h16l2 9v5H2v-5ZM2 14h6l1.5 2h5l1.5-2H22',
  panel:'M3 4h18v16H3zM9 4v16',
  devices:'M12 16H3V5h15v3M7 16v3m-3 0h7M15 10h6v11h-6z',
  phone:'M8 2.5h8a2 2 0 0 1 2 2v15a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2v-15a2 2 0 0 1 2-2zM11 18.5h2',
  up:'M12 20V4M5 11l7-7 7 7',
  caret:'M6 9l6 6 6-6',
  scissors:'M10 18a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0Zm11 0a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0ZM9 15.5 17 2.5m-2 13L7 2.5',
  capture:'M3 9V5a2 2 0 0 1 2-2h4m6 0h4a2 2 0 0 1 2 2v4m0 6v4a2 2 0 0 1-2 2h-4m-6 0H5a2 2 0 0 1-2-2v-4 M7 12h10m-5-5v10',
  relay:'M3 8h17l-4-4m5 12H4l4 4M20 8l-4 4M4 16l4-4',
  chevrons:'M7 9l5-5 5 5M7 15l5 5 5-5',
  edit:'m15 5 4 4M4 16l13-13a1.5 1.5 0 0 1 2 0l2 2a1.5 1.5 0 0 1 0 2L8 20l-5 1 1-5z',
  gear:'M10 2h4l.7 2.6 2.1 1.2 2.6-.7 2 3.5-1.9 2v2.8l1.9 2-2 3.5-2.6-.7-2.1 1.2L14 22h-4l-.7-2.6-2.1-1.2-2.6.7-2-3.5 1.9-2v-2.8l-1.9-2 2-3.5 2.6.7 2.1-1.2z M15.5 12a3.5 3.5 0 1 1-7 0 3.5 3.5 0 0 1 7 0',
  folder:'M3 6a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z M3 10h18',
  desktop:'M4 4h16a1 1 0 0 1 1 1v11H3V5a1 1 0 0 1 1-1M12 16v4m-4 0h8',
  previous:'m15 6-6 6 6 6',
  zoomIn:'M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Zm-2 5 6 6M7 10h6m-3-3v6',
  zoomOut:'M17 10a7 7 0 1 1-14 0 7 7 0 0 1 14 0Zm-2 5 6 6M7 10h6',
  fit:'M4 9V4h5m6 0h5v5m0 6v5h-5M9 20H4v-5',
  rotate:'M20 9a8 8 0 1 0 0 6M20 4v5h-5',
  image:'M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2zM3 17l6-6 4 4 3-3 5 5M16 8.5a1 1 0 1 1-2 0 1 1 0 0 1 2 0',
  eye:'M2 12q10-16 20 0-10 16-20 0M15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0',
  music:'M8 17V5l12-2v12M8 9l12-2M8 18a3 2.5 0 1 1-6 0 3 2.5 0 0 1 6 0m12-2a3 2.5 0 1 1-6 0 3 2.5 0 0 1 6 0',
  film:'M4 4h16v16H4zM10 8l6 4-6 4z',
  grid:'M3 4h18v16H3zM3 10h18M9 10v10M3 15h18',
  code:'m8 7-5 5 5 5m8-10 5 5-5 5M14 4l-4 16',
  more:'M5 12a.8.8 0 1 0 0 .1M12 12a.8.8 0 1 0 0 .1M19 12a.8.8 0 1 0 0 .1',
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
