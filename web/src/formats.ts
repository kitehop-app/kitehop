import type {FileState,Message} from './api'
export const types = {
  image: 'jpg jpeg jpe jfif pjpeg pjp png apng gif webp avif bmp ico cur heif heic tif tiff jxl',
  pdf: 'pdf',
  sheet: 'xlsx xlsm xltx xltm ods ots',
  slides: 'pptx pptm ppsx ppsm potx potm odp otp',
  document: 'docx docm dotx dotm odt ott epub',
  archive: 'zip jar war apk cbz tar tgz gz bz2 tbz tbz2',
  video: 'mp4 m4v mp4v mov qt 3gp 3gpp 3g2 webm mkv ogv ogm avi mpeg mpg mpe',
  audio: 'mp3 mp2 mpa m4a m4b mp4a m4r aac adts opus ogg oga wav wave flac weba mka aif aiff aifc caf',
  table: 'csv tsv tab',
  markdown: 'md markdown mdx',
  text: 'txt log asc nfo me ini cfg conf env toml yaml yml json jsonl ndjson srt vtt ass lrc tex bib diff patch rst properties sql html htm xhtml svg xml plist css scss less js mjs cjs ts tsx jsx vue svelte py ipynb go java rs c h cpp cc hpp cs php rb lua swift dart kt kts m mm sh zsh bat cmd ps1 r scala graphql proto dockerfile makefile gitignore',
}
export type Kind = keyof typeof types | 'other'
const extensions = new Map<string,Kind>()
for (const [kind, names] of Object.entries(types)) {
  for (const ext of names.split(' ')) extensions.set(ext,kind as Kind)
}

export function extension(name:string) {
  const dot=name.lastIndexOf('.')
  if (dot<0) return /^(dockerfile|makefile)$/i.test(name)?name.toLowerCase():''
  return name.slice(dot+1).toLowerCase()
}
export function imageMime(name:string) {
  const ext=extension(name)
  const aliases:Record<string,string>={jpg:'jpeg',jpe:'jpeg',jfif:'jpeg',pjpeg:'jpeg',pjp:'jpeg',tif:'tiff',ico:'x-icon',cur:'x-icon'}
  return 'image/'+(aliases[ext]||ext)
}

export const markdownLines = (source:string) => source.split(/\r?\n/,2001)
export const format = (name:string) => extensions.get(extension(name)) ?? 'other'
export const symbol = (kind:Kind) => ({
  video:'film',audio:'music',image:'image',pdf:'file',sheet:'grid',slides:'desktop',document:'file',
  table:'grid',markdown:'file',text:'code',archive:'archive',other:'file',
} as const)[kind]

export function decode(bytes:Uint8Array, known:boolean, truncated=false) {
  if (bytes[0]===255 && bytes[1]===254) return new TextDecoder('utf-16le').decode(bytes)
  if (bytes[0]===254 && bytes[1]===255) return new TextDecoder('utf-16be').decode(bytes)
  const sample = bytes.subarray(0,8192)
  if (sample.some(b=>b===0)) return
  try {
    return new TextDecoder('utf-8',{fatal:true}).decode(bytes,{stream:truncated})
  } catch {
    if (!known) return
    try { return new TextDecoder('gb18030',{fatal:true}).decode(bytes,{stream:truncated}) }
    catch { return new TextDecoder('windows-1252').decode(bytes) }
  }
}

export function table(text:string, delimiter:string) {
  const rows:string[][] = []
  let row:string[] = [], field='', quoted=false, truncated=false
  function cell() {
    if (row.length<64) row.push(field.slice(0,4096))
    else truncated=true
    if (field.length>4096) truncated=true
    field=''
  }
  for (let i=0;i<text.length;i++) {
    const c=text[i]
    if (c==='"' && (quoted || !field)) {
      if (quoted && text[i+1]==='"') { field+=c; i++ }
      else quoted=!quoted
    } else if (!quoted && c===delimiter) cell()
    else if (!quoted && (c==='\n'||c==='\r')) {
      if (c==='\r' && text[i+1]==='\n') i++
      cell()
      rows.push(row)
      row=[]
      if (rows.length>=1000) return {rows,truncated:truncated||i+1<text.length}
    } else field+=c
  }
  if (row.length||field) { cell(); rows.push(row) }
  return {rows,truncated}
}

export function hexDump(bytes:Uint8Array) {
  const result:string[]=[]
  for(let i=0;i<bytes.length;i+=16) {
    const row=[...bytes.subarray(i,i+16)]
    result.push(i.toString(16).padStart(8,'0')+'  '+row.map(b=>b.toString(16).padStart(2,'0')).join(' ').padEnd(48)+'  '+
      row.map(b=>b>=32&&b<=126?String.fromCharCode(b):'.').join(''))
  }
  return result.join('\n')
}

// Keep only view state between visits. The active tab owns the decoded data.
export interface Page {
  id:string
  device:string
  name:string
  size:number
  mark:{page:number,zoom:number,rotation:number,x:number,y:number,time:number}
}
export interface WebPage {
  id:string
  device:string
  name:string
  message:string
  url:string
  archive:boolean
}
export type PreviewPage=Page|WebPage

export function retainedPages(pages:PreviewPage[],device:string,archive:boolean,items:Message[]|undefined,readable:(file:Page)=>boolean){
  return pages.filter(p=>'url' in p
    ? !!device&&p.device===device&&p.archive===archive&&items?.some(m=>m.id===p.message)
    : readable(p)&&items?.some(m=>m.id===p.id))
}

export function webPageID(){return crypto.randomUUID().replaceAll('-','')}

export function openWebPage(pages:PreviewPage[],device:string,archive:boolean,message:string,url:string,id:string){
  const web=pages.filter(p=>'url' in p)
  const existing=web.find(p=>p.device===device&&p.archive===archive&&p.message===message&&p.url===url)
  if(existing)return {active:existing.id,pages}
  if(web.length>=8)return
  return {active:id,pages:[...pages,{device,archive,id,message,url,name:new URL(url).host}]}
}

export function addPage(pages:PreviewPage[],file:Omit<Page,'mark'>){
  if (pages.some(p=>p.device===file.device && p.id===file.id)) return pages
  return [...pages,{...file,mark:{page:0,zoom:1,rotation:0,x:0,y:0,time:0}}]
}
export function closePage(pages:PreviewPage[],active:string,id:string) {
  const index=pages.findIndex(p=>p.id===id)
  const rest=pages.filter(p=>p.id!==id)
  return {pages:rest,active:active===id?(rest[index] || rest[index-1])?.id || '':active}
}

export function nearby(previous:Message, next:Message) {
  const elapsed=next.time_ms-previous.time_ms
  return previous.author===next.author && previous.author_removed===next.author_removed &&
    elapsed>=0 && elapsed<300_000 && new Date(previous.time_ms).toDateString()===new Date(next.time_ms).toDateString()
}

// Keep captioned photos in their own row while using the same preview as other photos.
export function attachmentView(item:Message,file?:FileState) {
  if(!item.file || !file?.complete || file.cleared) return 'details'
  if(format(item.file)==='image') return file.size && file.size<=8*1024*1024 ? 'image' : 'compact'
  return item.text ? 'details' : 'compact'
}

// Keep each message intact. Never compact across a caption, unavailable file,
// intervening message, author change or calendar day.
export function albumRows(items:Message[], files?:ReadonlyMap<string,FileState>) {
  const rows:Message[][]=[]
  let album:Message[]|undefined
  for(const item of items){
    if(!item.text && attachmentView(item,files?.get(item.id))==='image'){
      if(!album || album.length===3 || !nearby(album[0],item)){
        album=[]
        rows.push(album)
      }
      album.push(item)
    }else{
      album=undefined
      rows.push([item])
    }
  }
  return rows
}

export type SearchKind = 'files' | 'media' | 'links' | 'music'
export interface Search {text:string, kind?:SearchKind, date?:string}
export const hasFilters=({text,kind,date}:Search)=>!!(text.trim()||kind||date)

// Use the local day for both message matching and history requests.
export function localDate(ms:number) {
  const d=new Date(ms)
  return [d.getFullYear(),String(d.getMonth()+1).padStart(2,'0'),String(d.getDate()).padStart(2,'0')].join('-')
}

export function matchesSearch({text,kind,date}:Search) {
  const needle=text.trim().toLowerCase()
  return (message:Message)=>{
    if(date && localDate(message.time_ms)!==date)return false
    const file=message.file||''
    const body=message.text||''
    if(kind==='files' && (!file||['image','audio','video'].includes(format(file))))return false
    if(kind==='media' && !['image','video'].includes(format(file)))return false
    if(kind==='music' && format(file)!=='audio')return false
    if(kind==='links' && !/https?:\/\//i.test(body))return false
    return !needle || file.toLowerCase().includes(needle) || body.toLowerCase().includes(needle)
  }
}

export function historyPath(query:Search,before?:string) {
  const params=new URLSearchParams({limit:'20'})
  if(query.text.trim())params.set('q',query.text.trim())
  if(query.kind)params.set('kind',({files:'file',media:'media',links:'link',music:'music'})[query.kind])
  if(before)params.set('before',before)
  if(query.date) {
    const day=new Date(query.date+'T00:00:00')
    // An invalid range must never become an unbounded request (to=0).
    if(day.getFullYear()<1970 || localDate(day.getTime())!==query.date)return
    params.set('from',String(Math.max(0,day.getTime())))
    day.setDate(day.getDate()+1)
    if(!(day.getTime()>0))return
    params.set('to',String(day.getTime()))
  }
  return 'history?'+params
}
