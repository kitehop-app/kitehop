// Calendar arithmetic uses UTC fields for whole days only. The search layer
// converts the resulting date string to boundaries in the user's time zone.
export const firstDay = '1970-01-01'
export const lastDay = '9999-12-31'

function stamp(iso:string) {
  return new Date(iso+'T00:00:00Z')
}

function bounded(ms:number) {
  return new Date(Math.max(Date.parse(firstDay),Math.min(ms,Date.parse(lastDay)))).toISOString().slice(0,10)
}

export function moveMonth(iso:string,by:number) {
  const d=stamp(iso)
  const last=new Date(Date.UTC(d.getUTCFullYear(),d.getUTCMonth()+by+1,0)).getUTCDate()
  return bounded(d.setUTCMonth(d.getUTCMonth()+by,Math.min(last,d.getUTCDate())))
}

export function moveDay(iso:string,key:string,year=false) {
  if(key==='PageUp'||key==='PageDown')return moveMonth(iso,(key==='PageUp'?-1:1)*(year?12:1))
  const d=stamp(iso)
  const weekday=(d.getUTCDay()+6)%7
  const delta:Record<string,number>={ArrowLeft:-1,ArrowRight:1,ArrowUp:-7,ArrowDown:7,Home:-weekday,End:6-weekday}
  if(Object.hasOwn(delta,key))return bounded(d.setUTCDate(d.getUTCDate()+delta[key]))
}

export function monthGrid(iso:string) {
  const start=stamp(iso.slice(0,7)+'-01')
  const offset=(start.getUTCDay()+6)%7
  return Array.from({length:42},(_,i)=>{
    const d=new Date(start.getTime()+(i-offset)*86400000)
    if(d.getUTCFullYear()<1970||d.getUTCFullYear()>9999)return ''
    return d.toISOString().slice(0,10)
  })
}
