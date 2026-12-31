import darkMark from './assets/mark-dark.svg'
import lightMark from './assets/mark-light.svg'
import smallDarkMark from './assets/mark-dark-small.svg'
import smallLightMark from './assets/mark-light-small.svg'
import darkLogo from './assets/wordmark-dark.svg'
import lightLogo from './assets/wordmark-light.svg'

const paths = {
  pin:'M15 3l6 6-3 1-4 5-1 5-9-9 5-1 5-4 1-3zM8.5 15.5 3 21',
  home:'M3 10l9-8 9 8v10a1 1 0 0 1-1 1h-5v-8H9v8H4a1 1 0 0 1-1-1z',
  briefcase:'M3 7h18v13H3zM8 7V4h8v3M3 11l9 2 9-2M12 12v3',
  school:'m2 9 10-5 10 5-10 5zM6 11v6q6 5 12 0v-6M22 9v8',
  heart:'M12 21 3 12C-2 5 7 0 12 6 17 0 26 5 21 12Z',
  travel:'M3 10l7 1 7-7c3-3 6-1 3 3l-7 7 1 7-2 1-3-6-5 1-1-1 2-3-4-2z',
  camera:'M3 7h4l2-3h6l2 3h4v13H3zM16 13a4 4 0 1 1-8 0 4 4 0 0 1 8 0z',
  game:'M7 6h10q3 0 4 6l1 5q0 4-3 2l-4-4H9l-4 4q-3 2-3-2l1-5q1-6 4-6zM8 9v4m-2-2h4m5 1h.2m2-2h.2',
  coffee:'M4 7h13v6c0 8-13 8-13 0zM17 8h2a3 3 0 0 1 0 6h-2M3 21h16M7 2v2m4-2v2m4-2v2',
  book:'M12 6q-4-3-10-2v15q5-1 10 2 5-3 10-2V4q-6-1-10 2v15',
  rocket:'M7 14C10 6 16 3 21 3c0 5-3 11-11 14zM8 12H3l3-5h5m1 9v5l5-3v-5M7 17q-3 0-4 4 4-1 4-4M17 9a2 2 0 1 1-4 0 2 2 0 1 1 4 0',
  star:'M12 2.5 15 9l7 .9-5.1 4.9 1.2 7-6.1-3.4-6.1 3.4 1.2-7L2 9.9 9 9z',
  calendar:'M4 5h16v16H4zM4 10h16M8 3v4m8-4v4M8 14h2m4 0h2m-8 3h2',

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
  external:'M14 4h6v6M20 4 10 14M10 5H5a1 1 0 0 0-1 1v13a1 1 0 0 0 1 1h13a1 1 0 0 0 1-1v-5',
  back:'m14 5-7 7 7 7',
  forward:'m10 5 7 7-7 7',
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

export function Logo() {
  return <picture className="mark">
    <source media="(max-height: 560px) and (prefers-color-scheme: dark)" srcSet={smallDarkMark}/>
    <source media="(max-height: 560px)" srcSet={smallLightMark}/>
    <source media="(prefers-color-scheme: dark)" srcSet={darkMark}/>
    <img src={lightMark} alt="" draggable={false} width="40" height="40"/></picture>
}

export function Illustration() {
  return <picture className="illustration"><source media="(prefers-color-scheme: dark)" srcSet={darkLogo}/>
    <img src={lightLogo} alt="KiteHop" draggable={false}/></picture>
}
