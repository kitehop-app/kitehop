import type {PanelInput,PanelStatus} from './webPanel'

export interface Device {
  id: string
  name: string
  original_name?: string
  primary_id?: string
  online: boolean
  current: boolean
  removed: boolean
}
export interface Preferences {
  language: 'system' | 'zh' | 'en'
  preview: 'private' | 'source' | 'full'
}
export interface Status {
  verifying?:boolean
  noVerifier?:boolean
  id: string
  name: string
  devices: Device[]
  grouped: boolean
  removed: boolean
  fallback: boolean
  pending: boolean
  rejoin_pending: boolean
  rejoin_token?: string
  preferences?: Preferences
  attachments?: boolean
  previews?: boolean
}
export function canPair(status?:Status) {
  return !!status && !status.removed && !status.pending && !status.rejoin_pending
}

export interface Message {
  id: string
  time_ms: number
  author: string
  author_removed: boolean
  text?: string
  file?: string
}
export function content(message: Message, fallback='Attachment') {
  if (!message.file) return message.text || ''
  return fileName(message.file,fallback) + (message.text ? '\n'+message.text : '')
}
export interface FileState {
  id: string
  size?: number
  saved: number
  complete: boolean
  cleared: boolean
  local: boolean
  holders: string[]
  state: 'waiting' | 'downloading' | 'manual' | 'cleared' | 'ready' | 'space' | 'limit' | 'failed'
}
export interface FileListResponse {
  device: string
  usage: number
  limit: number
  auto_limit: number
  files: FileState[]
}
export interface Packet {
  type: string
  id?: string
  restore?: boolean
  message?: Message
  prompt?: string
  code?: string
  name?: string
  error?: string
}
type Input = Record<string, string | number | boolean | string[]>

const sessionKey = 'kitehop.window'
let key = ''

export async function login(signal: AbortSignal) {
  const hash = new URLSearchParams(location.hash.slice(1))
  const token = hash.get('token')
  if (token) sessionStorage.setItem('kitehop.chrome',hash.get('mac')==='1'?'mac':hash.get('win')==='1'?'windows':'')
  document.documentElement.classList.toggle('mac',sessionStorage.getItem('kitehop.chrome')==='mac')
  document.documentElement.classList.toggle('windows',sessionStorage.getItem('kitehop.chrome')==='windows')
  if (location.hash) history.replaceState(null, '', location.pathname)
  if (!token) {
    key = sessionStorage.getItem(sessionKey) || ''
    if (!key) throw Error('session')
    return
  }
  const response = await fetch('/session', {
    signal, method: 'POST', credentials: 'same-origin', redirect: 'error',
    headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ token }),
  })
  if (!response.ok) throw Error('session')
  const data = await response.json()
  if (signal.aborted || typeof data.key !== 'string' || !data.key) throw Error('session')
  // Cookies are shared across ports. Keep the second credential scoped
  // to this tab and origin, including when the user refreshes the page.
  sessionStorage.setItem("kitehop.captureKey",data.captureKey===true?"1":"0")
  sessionStorage.setItem("kitehop.capture",data.capture===true?"1":"0")
  sessionStorage.setItem('kitehop.webLinks',data.webLinks===true?'1':data.webLinks===false?'0':'')
  sessionStorage.setItem('kitehop.webPanel',data.webPanel===true?'1':'0')
  sessionStorage.setItem('kitehop.panelSeq','0')
  key = data.key
  sessionStorage.setItem(sessionKey, key)
}

export function fileName(name: string, fallback='') {
  return (name.split(/[\\/]/).pop() || '').replace(/[\p{Cc}\p{Cf}]/gu, '').trim() || fallback
}

export function holderNames(devices: Device[]) {
  const names = new Map<string,string>()
  const seen = new Set<string>(), duplicates = new Set<string>()
  for (const d of devices) {
    if (!d.current) continue
    const name = d.name.replace(/[\p{Cc}\p{Cf}]/gu, '').trim() || d.id.slice(0,12)
    names.set(d.id,name)
    if (seen.has(name)) duplicates.add(name)
    seen.add(name)
  }
  for (const [id,name] of names) {
    if (duplicates.has(name)) names.set(id,name+' · '+id.slice(0,12))
  }
  return names
}

export type FileAction = 'fetch' | 'export' | 'clear'
export class StreamEnded extends Error {}

async function requireSuccess(response:Response) {
  if(response.ok)return
  if(response.status===403)throw Error('session')
  const raw=(await response.json().catch(()=>null))?.error
  const code=typeof raw==='string'?raw:''
  if((response.status===423&&!code||code==='verification_required')&&typeof window!=='undefined')window.dispatchEvent(new Event('kitehop-verify'))
  throw Error(code||'service')
}

export function client(chat:string) {
  if(chat&&!/^[0-9a-f]{32}$/.test(chat))throw Error('input')
  const prefix=chat?'chats/'+chat+'/':''
  async function request(path: string, signal: AbortSignal, input?: Input | File, remove = false) {
    const file = input instanceof File
    const response = await fetch('/api/' + (path.startsWith('media/') ? '' : prefix) + path, {
      signal, cache: 'no-store', redirect: 'error', credentials: 'same-origin',
      method: remove ? 'DELETE' : input ? 'POST' : 'GET',
      headers: { 'X-KiteHop': key, 'Content-Type': file ? 'application/octet-stream' : 'application/json' },
      body: file ? input : input && JSON.stringify(input),
    })
    await requireSuccess(response)
    return response
  }

  async function upload(device: string, file: File, caption: string, signal: AbortSignal) {
    const name = fileName(file.name)
    if (!name || name === '.' || name === '..') throw Error('input')
    if (new TextEncoder().encode(caption).length > 2048) throw Error('caption')
    const path = 'files?name=' + encodeURIComponent(name) + '&device=' + encodeURIComponent(device)
      + (caption ? '&caption=' + encodeURIComponent(caption) : '')
    const result = await (await request(path, signal, file)).json()
    if (!result?.id) throw Error('service')
  }

  async function fileAction(device: string, id: string, verb: FileAction, signal: AbortSignal) {
    const result = await (await request('files/' + encodeURIComponent(id) + '/' + verb, signal, {device})).json()
    if (!result || typeof result !== 'object') throw Error('service')
    if (verb === 'clear' && result.cleanup) return 'cleanup'
    if (verb !== 'export' || result.url === undefined || signal.aborted) return
    // Only a same-origin, one-use download ticket can reach the browser.
    // The native window saves directly and never needs a link.
    if (typeof result.url !== 'string' || !/^\/api\/download\/[A-Za-z0-9_-]+$/.test(result.url)) throw Error('service')
    const link = document.createElement('a')
    link.href = result.url
    link.download = ''
    link.referrerPolicy = 'no-referrer'
    document.body.append(link)
    link.click()
    link.remove()
    return 'download'
  }

  async function get<T>(path: string, signal: AbortSignal): Promise<T> {
    return (await request(path, signal)).json()
  }

  async function action(path: string, signal: AbortSignal, input: Input) {
    const response = await request(path, signal, input)
    return response.json() as Promise<{id?:string,cleanup?:boolean}>
  }

  // Keep changes from different windows independent. Only the status feed
  // updates the controls, so a late POST reply cannot undo a newer choice.
  async function setPreference<K extends keyof Preferences>(field: K, value: Preferences[K], signal: AbortSignal) {
    const response = await request('preferences', signal, {[field]:value})
    const result: Preferences = await response.json()
    if (result?.[field] !== value) throw Error('service')
  }

  async function remove(path: string, signal: AbortSignal) {
    const response = await request(path, signal, undefined, true)
    await response.json()
  }

  // A chunk can contain partial UTF-8 characters and several complete events.
  // Cancel the reader even when a consumer stops at the first terminal event.
  async function* stream(path: string, signal: AbortSignal, input?: Input) {
    const response = await request(path, signal, input)
    if (!response.body) throw Error('service')
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
    let rest = ''
    try {
      for (;;) {
        const {done, value} = await reader.read()
        if (done) throw rest ? Error('service') : new StreamEnded('service')
        const lines = (rest + value).split('\n')
        rest = lines.pop()!
        for (const line of lines) {
          if (!line || signal.aborted) continue
          const event: Packet = JSON.parse(line)
          if (path === 'archives' && event.type === 'error' && event.error === 'expired') {
            throw new StreamEnded('expired')
          }
          if (event.type === 'error') throw Error(event.error || 'service')
          yield event
        }
      }
    } finally {
      await reader.cancel().catch(() => {})
    }
  }

  function readPreview(device:string, id:string, mode:'bytes'|'document'|'media', signal:AbortSignal, limit?:number) {
    return request('files/'+encodeURIComponent(id)+'/preview',signal,{device,mode,...(limit ? {limit} : {})})
  }
  const ticket = /^\/api\/media\/[A-Za-z0-9_-]+$/
  async function mediaURL(device:string,id:string,signal:AbortSignal) {
    const {url} = await (await readPreview(device,id,'media',signal)).json()
    if (typeof url!=='string'||!ticket.test(url)) throw Error('service')
    const release = () => { void request(url.slice(5),AbortSignal.timeout(4000),undefined,true).catch(()=>{}) }
    if (signal.aborted) { release(); throw Error('canceled') }
    signal.addEventListener('abort',release,{once:true})
    return url as string
  }

  return {get, action, upload, fileAction, setPreference, remove, stream, readPreview, mediaURL, StreamEnded}
}
export type Client = ReturnType<typeof client>
export const {get, action, upload, fileAction, setPreference, remove, stream, readPreview, mediaURL}=client('')

export interface Chat {
  id:string
  name:string
  device:string
  primary:boolean
  grouped:boolean
  pending:boolean
  incoming?:boolean
  dissolved?:boolean
  hidden?:boolean
  can_dissolve?:boolean
  icon?:string
  last_message?:Message
  author_name?:string
  members?:string[]
  pending_devices?:string[]
}
export type ChatAction='leave'|'dissolve'
export function canEndChat(chat:Chat, action:ChatAction) {
  return !chat.primary && chat.grouped && !chat.pending && !chat.incoming &&
    (action==='leave' || action==='dissolve' && !chat.dissolved && chat.can_dissolve===true)
}
export async function archiveChat(chat:Chat,signal:AbortSignal) {
  if(!isChat(chat)||!chat.dissolved||!canEndChat(chat,'leave'))throw Error('forbidden')
  const result=await client(chat.id).action('visibility',signal,{device:chat.device,hidden:!chat.hidden})
  if(!result||typeof result!=='object'||Array.isArray(result)||'error' in result)throw Error('service')
}
export function canInvite(chat:Chat) {
  return !chat.primary && chat.grouped && !chat.incoming && !chat.pending && !chat.dissolved
}
export async function endChat(chat:Chat, action:ChatAction, signal:AbortSignal) {
  if(!isChat(chat)||!canEndChat(chat,action))throw Error('forbidden')
  const result=await client(chat.id).action(action,signal,{device:chat.device})
  if(!result||typeof result!=='object'||Array.isArray(result)||'error' in result||
    result.cleanup!==undefined&&typeof result.cleanup!=='boolean')throw Error('service')
  return result.cleanup===true
}
function validDevice(id:unknown) {
  return typeof id==='string'&&/^[a-f0-9]{64}$/.test(id)
}

export function restoreNotice(packet:Packet) {
  if(packet.type!=='added'||packet.restore!==true)return
  return !packet.error&&packet.id&&validDevice(packet.id)?{replacement:packet.id}:{replacement:'',error:packet.error||'service'}
}

interface RestoreChat {id:string,name?:string}
type Progress='waiting'|'complete'|'attention'
export interface RestoreRequest {
  replacement:string
  state:'choose'|Progress
  previous?:string
  reason?:string
  options?:{device:string,chats?:RestoreChat[]}[]
  chats?:(RestoreChat&{state:Progress,reason?:string})[]
}

export async function listRestores(base:Chat,signal:AbortSignal){
  if(!isChat(base)||!base.primary)throw Error('input')
  const result=await client(base.id).get<{requests?:RestoreRequest[]}>('restore',signal)
  const other=(id:string)=>validDevice(id)&&id!==base.device
  const progress=(state:Progress)=>['waiting','complete','attention'].includes(state)
  const unique=(ids:string[])=>new Set(ids).size===ids.length
  function rooms(list:RestoreChat[]=[]){
    return Array.isArray(list)&&list.every(c=>c&&typeof c.id==='string'&&/^[a-f0-9]{32}$/.test(c.id)&&
      c.id!==base.id&&(c.name===undefined||typeof c.name==='string'))&&unique(list.map(c=>c.id))
  }
  function valid(r:RestoreRequest){
    if(!r||!other(r.replacement)||!rooms(r.chats)||r.chats?.some(c=>!progress(c.state)))return false
    if(r.state!=='choose')return progress(r.state)&&!!r.previous&&other(r.previous)&&r.previous!==r.replacement
    const {options=[]}=r
    return r.previous===undefined&&Array.isArray(options)&&unique(options.map(o=>o?.device))&&
      options.every(o=>o&&other(o.device)&&o.device!==r.replacement&&rooms(o.chats))
  }
  if(!result||typeof result!=='object'||Array.isArray(result))throw Error('service')
  const {requests=[]}=result
  if(!Array.isArray(requests)||!requests.every(valid)||!unique(requests.map(r=>r.replacement)))throw Error('service')
  return requests
}

export type RestoreChoice={previous:string,chats:string[]}|{previous:string,stop:true}

// A refresh may shrink a choice, but never select another device or add
// a chat. Returning nothing preserves a still-valid selection and focus.
export function reviseRestore(status:Status,request:RestoreRequest,previous:string,selected:string[]){
  if(!previous)return
  const old=status.devices.find(d=>d.id===previous&&d.current&&!d.removed)
  const option=request.options?.find(o=>o.device===previous)
  if(!option||old?.online!==false)return {previous:'',chats:[]}
  const chats=selected.filter(id=>option.chats?.some(c=>c.id===id))
  if(chats.length!==selected.length)return {previous,chats}
}

export async function submitRestore(base:Chat,status:Status,request:RestoreRequest,choice:RestoreChoice|undefined,signal:AbortSignal){
  const {replacement,state}=request
  if(!isChat(base)||!base.primary||status.removed||base.device!==status.id||!validDevice(replacement)||replacement===base.device)throw Error('rejoin_state')
  const body:Input={device:base.device,replacement}
  if(choice&&'stop' in choice){
    const {previous}=choice
    if(choice.stop!==true||'chats' in choice||!['waiting','attention'].includes(state)||request.previous!==previous||
       !validDevice(previous)||previous===replacement||previous===base.device)throw Error('rejoin_state')
    body.previous=previous
    body.stop=true
  }else if(choice){
    const {previous,chats}=choice
    const option=request.options?.find(o=>o.device===previous)
    const live=(id:string)=>status.devices.find(d=>d.id===id&&d.current&&!d.removed)
    if(!canPair(status)||state!=='choose'||!option||!validDevice(previous)||previous===replacement||previous===base.device||
      !live(replacement)?.online||live(previous)?.online!==false||new Set(chats).size!==chats.length||
      !chats.every(id=>id!==base.id&&option.chats?.some(c=>c.id===id)))throw Error('rejoin_state')
    body.previous=previous
    body.chats=chats
  }else{
    if(state!=='choose'&&state!=='complete')throw Error('rejoin_state')
    body.dismiss=true
  }
  const result=await client(base.id).action('restore',signal,body)
  if(!result||typeof result!=='object'||Array.isArray(result)||'error' in result)throw Error('service')
}

// A changed excerpt or display name should not restart a paginated search.
export function searchScope(entries:Chat[]){
  return entries.filter(c=>c.grouped).map(c=>c.id+'/'+c.device).sort().join(',')
}
export function isChat(c:unknown):c is Chat{
  if(!c||typeof c!=='object')return false
  const row=c as Partial<Chat>
  const latest=row.last_message
  if(latest!==undefined&&(!latest||!validDevice(latest.author)||!Number.isSafeInteger(latest.time_ms)||
    (latest.file!==undefined&&typeof latest.file!=='string')||(latest.text!==undefined&&typeof latest.text!=='string')))return false
  for(const ids of [row.members,row.pending_devices]){
    if(ids!==undefined&&(!Array.isArray(ids)||!ids.every(validDevice)))return false
  }
  for(const flag of [row.incoming,row.dissolved,row.hidden,row.can_dissolve]){
    if(flag!==undefined&&typeof flag!=='boolean')return false
  }
  if(row.primary&&row.dissolved)return false
  if(row.hidden&&(!row.dissolved||!row.grouped||row.pending||row.incoming))return false
  if(row.icon!==undefined&&typeof row.icon!=='string'||row.author_name!==undefined&&typeof row.author_name!=='string')return false
  return typeof row.id==='string'&&/^[a-f0-9]{32}$/.test(row.id)&&typeof row.name==='string'&&
    validDevice(row.device)&&typeof row.primary==='boolean'&&
    typeof row.grouped==='boolean'&&typeof row.pending==='boolean'
}
// A pending archive action refers to a particular snapshot of its row.
// An unrelated chat changing must not invalidate it. A visibility change
// followed by a restore must, even when the final values look the same.
export function mergeDirectory(old:Chat[]|undefined,list:Chat[]):Chat[]{
  if(!old)return list
  const previous=new Map(old.map(row=>[row.id,row]))
  const next=list.map(row=>{
    const before=previous.get(row.id)
    return before&&JSON.stringify(before)===JSON.stringify(row)?before:row
  })
  return old.length===next.length&&next.every((row,i)=>row===old[i])?old:next
}

export async function listChats(signal:AbortSignal) {
  const result=await get<{chats:Chat[]}>('chats',signal)
  if(!Array.isArray(result?.chats) || !result.chats.every(isChat)||result.chats.filter(c=>c.primary).length!==1) throw Error('service')
  return result.chats
}

export async function supportsChats(signal:AbortSignal) {
  const response=await fetch('/api/status',{signal,credentials:'same-origin',cache:'no-store',redirect:'error',headers:{'X-KiteHop':key}})
  await requireSuccess(response)
  await response.json()
  return response.headers.get('KiteHop-Chats')==='1'
}

// Only the native window owns this preference. Changing it can require a
// system prompt, so the caller supplies the window lifetime, not a short timer.
export async function appLock(signal:AbortSignal, enabled?:boolean):Promise<boolean> {
  const reply:unknown=enabled===undefined ? await get('app-lock',signal) : await action('app-lock',signal,{enabled})
  if(!reply || typeof reply!=='object' || 'error' in reply || !('enabled' in reply) ||
      typeof reply.enabled!=='boolean' || (enabled!==undefined && reply.enabled!==enabled))throw Error('service')
  return reply.enabled
}

export function canCapture(){return sessionStorage.getItem('kitehop.capture')==='1'}

// Reject ambiguous input before URL can silently repair slashes, drop
// controls or strip an empty userinfo field. Never rebuild the query.
export function webURL(raw:string) {
  const authority=/^https?:\/\/([^/?#]+)/i.exec(raw)?.[1]
  if(!authority||/[@%]|:$/.test(authority)||/[\s\p{Cc}\p{Cf}\p{Cs}\\"]|%(?![\da-f]{2})/iu.test(raw))return
  try {
    const url=new URL(raw)
    if(url.hostname&&url.port!=='0'&&!url.username&&!url.password&&url.href.length<=16384)return url.href
  }catch{/* Invalid hosts and ports stay plain text. */}
}

export async function openWebLink(raw:string,signal:AbortSignal) {
  const url=webURL(raw)
  if(!url||signal.aborted)throw Error('input')
  const mode=sessionStorage.getItem('kitehop.webLinks')
  if(mode==='0'){
    window.open(url,'_blank','noopener,noreferrer')
    return
  }
  if(mode!=='1')throw Error('service')
  const reply:unknown=await action('open-link',signal,{url})
  if(!reply||typeof reply!=='object'||'error' in reply||!('ok' in reply)||reply.ok!==true)throw Error('service')
}

export function hasWebPanel(){return sessionStorage.getItem('kitehop.webPanel')==='1'}

// Sequence numbers belong to the window session, including page reloads.
export async function webPanel(input:PanelInput,signal?:AbortSignal):Promise<PanelStatus>{
  const seq=Number(sessionStorage.getItem('kitehop.panelSeq'))+1
  if(!hasWebPanel()||!Number.isSafeInteger(seq)||seq<1||signal?.aborted)throw Error('service')
  sessionStorage.setItem('kitehop.panelSeq',String(seq))
  const response=await fetch('/api/web-panel',{
    method:'POST',signal,cache:'no-store',redirect:'error',credentials:'same-origin',
    keepalive:!input.pages.length,
    headers:{'X-KiteHop':key,'Content-Type':'application/json'},
    body:JSON.stringify({...input,seq}),
  })
  await requireSuccess(response)
  const data=await response.json()
  if(typeof data?.url!=='string'||(data.url&&!webURL(data.url))||
      !['back','forward','loading','close'].every(k=>typeof data[k]==='boolean')||
      ![undefined,'','failed','download','unavailable'].includes(data.error))throw Error('service')
  return data
}

// Native operations are window-bound and never reach a peer or chat route.
export function hasCaptureKey(){return canCapture()&&sessionStorage.getItem('kitehop.captureKey')==='1'}

export async function screenRequest(verb:''|'shortcut'|'with-app'|'present'|'permission'|'dismiss'|'save'|'close',signal:AbortSignal,token='',image?:Blob){
  const response=await fetch('/api/capture'+(verb?'/'+verb:''),{
    method:'POST',signal,cache:'no-store',redirect:'error',credentials:'same-origin',
    headers:{'X-KiteHop':key,'Content-Type':image?'image/png':'application/json',
      ...(image?{'X-KiteHop-Capture':token}:{})},
    body:image||JSON.stringify(token?{token}:{}),
  })
  if(!response.ok){
    const body=await response.json().catch(()=>null)
    throw Error(typeof body?.error==='string'&&body.error?body.error:'capture_unavailable')
  }
  return response
}
