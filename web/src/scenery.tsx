// Layered landscape for the quiet space below the device list.
export function Horizon(){
  return <div className="horizon" aria-hidden="true">
    <svg viewBox="0 0 300 224" preserveAspectRatio="xMidYMax slice" fill="none">
      <defs>
        <linearGradient id="dawn" x1="0" y1="0" x2="0" y2="1">
          <stop stopColor="var(--panel)"/><stop offset=".44" stopColor="var(--haze)"/>
          <stop offset="1" stopColor="var(--sunset)"/>
        </linearGradient>
        <linearGradient id="lake" x1="0" y1="0" x2="0" y2="1">
          <stop stopColor="var(--snow)"/><stop offset="1" stopColor="var(--haze)"/>
        </linearGradient>
      </defs>
      <path fill="url(#dawn)" d="M0 0H300V224H0z"/>
      <circle fill="var(--sun)" cx="222" cy="105" r="25"/>
      <g fill="var(--snow)" opacity=".7">
        <path d="M-5 100h110L67 96c-7-10-24-11-32-4L9 94zM130 128h105l-40-5-18-5-14 5zM250 74h75l-23-7-15 3-15 1z"/>
        <path d="M45 63h42l-14-3-8-2-6 3zM123 88h49l-14-3-13 1z"/>
      </g>
      <path fill="var(--ridge)" d="M0 170v-41l25 6 40-18 25 16 21-6 17 6 15-4 29 11 11-6 25 4 30-15 10 2 30-20 22 11v55z"/>
      <path fill="var(--slope)" d="M0 149l53-12 30 5 15-2 24 6 17-1 41 9 15-2 12-4 29-3 20-14 17 1 27-13v58H0z"/>
      <path fill="url(#lake)" d="M0 159h300v65H0z"/>
      <path fill="var(--shore)" d="M0 134l31 12 23 1 14 7 54 8 38 8H70l-70 9zm300 2-16 7-25 6-13 6-51 10h105z"/>
      <path fill="var(--slope)" d="M0 161l66 7 48 13-75-4L0 194zm300 1-30 6-59 8 48 5 41 13z" opacity=".45"/>
      <path fill="var(--shore)" d="M0 165l68 13 25 9 47 5 57 32H0zM300 167l-25 7-6 6-46 10-34 12-28 22h139z"/>
      <path stroke="var(--snow)" strokeLinecap="round" opacity=".8" d="M148 176h57m-85 5h54m17-12h24m-64 15h38m-36 8h17"/>
      <path fill="var(--front)" d="M0 166q35 4 62 22l26 4 44 17 43 15H0zm300 8-15 11-42 8-18 8-38 6-57 17h170z"/>
      <g fill="var(--front)">{[7,16,20,27,38,44,56,61,78,242,250,261,273,282,289,293].map((x,i)=>{
        const scale=.38+(i*11%9)/12
        return <path key={x} transform={'translate('+x+' '+(178+Math.min(x,300-x)*.32)+') scale('+scale+')'} d="M0-36-6-17-3-18-9-6-5-7-12 3H-1v6h2V3h11L6-8l4 2-7-13 3 2z"/>
      })}</g>
      <g transform="translate(105 55) rotate(-15)">
        <path stroke="var(--accent)" strokeWidth=".95" d="M-8 14C-22 29-3 32-17 45s-37 1-48 17 3 27-26 36"/>
        <path fill="#638cf9" d="M-14-5 10-16 15 6-8 15z"/>
        <path fill="#abcaff" d="M-14-5 10-16 0 0z"/>
        <path fill="#4165cc" d="M-8 15 0 0 15 6z"/><path fill="#2e4e9e" d="M-14-5 0 0-8 15z"/>
        <path fill="var(--accent)" d="M-15 26l4 3 4-4-1 7-3-2-4 3zM-25 46l3 3 1-5 3 5-3 1-1 4z"/>
      </g>
    </svg>
  </div>
}
