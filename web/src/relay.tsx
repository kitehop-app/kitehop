import {useEffect,useLayoutEffect,useRef,useState} from 'react'
import {createPortal} from 'react-dom'
import {client} from './api'
import {Icon} from './art'
import {useChats} from './chats'
import {Modal} from './dialog'
import {bytes} from './files'
import {useLifetime} from './live'
import {describe,useT} from './language'
import {contents,fromPaste,packText,textFits,readClipboard,writeClipboard,type Clip} from './clipboard'
import './relay.css'

type Peer={id:string,name:string}
type Offer=Peer & {peer:string,kind:Clip['kind'],size:number,expires:number}
type Route={id:string,name:string,device:string,peers:Peer[],pending:Offer[]}
type Value=string|Blob

function named(item:Peer){
  return typeof item?.id==='string'&&!!item.id&&typeof item.name==='string'
}
function validOffer(item:Offer){
  return named(item)&&typeof item.peer==='string'&&!!item.peer&&
    (item.kind==='text'||item.kind==='png')&&Number.isSafeInteger(item.size)&&item.size>0&&Number.isSafeInteger(item.expires)
}
async function readRoute(id:string,signal:AbortSignal){
  const r=await client(id).get<Pick<Route,'device'|'peers'|'pending'>>('relay',signal)
  if(typeof r?.device!=='string'||!r.device||!Array.isArray(r.peers)||!r.peers.every(named)||
    !Array.isArray(r.pending)||!r.pending.every(validOffer))throw Error('service')
  return r
}

function ClipPreview({value}:{value:Value}){
  const [image,show]=useState('')
  useLayoutEffect(()=>{
    if(typeof value==='string'){show('');return}
    const url=URL.createObjectURL(value)
    show(url)
    return ()=>URL.revokeObjectURL(url)
  },[value])
  return typeof value==='string'?<blockquote dir="auto" className="clip-text">{value.slice(0,700)}{value.length>700?'…':''}</blockquote>:
    image?<img className="clip-image" src={image} alt=""/>:null
}

export function Relay({notify}:{notify:(s:string)=>void}){
  const t=useT()
  const {entries}=useChats()
  const [open,setOpen]=useState(false)
  const [routes,setRoutes]=useState<Route[]>([])
  const [failed,setFailed]=useState(false)
  const [version,refresh]=useState(0)
  const [selection,select]=useState('')
  const [outgoing,stage]=useState<string|{clip:Clip,value:Blob}>('')
  const [reading,setReading]=useState<'read'|'paste'>()
  const read=useRef<AbortController|null>(null)
  const input=useRef<HTMLTextAreaElement>(null)
  const [incoming,take]=useState<{value:Value,expires:number}>()
  const [busy,setBusy]=useState(false)
  const pending=useRef(false)
  const panel=useRef<HTMLDivElement>(null)
  const [error,setError]=useState<unknown>()
  const life=useLifetime()
  const imageDraft=typeof outgoing!=='string'
  function focusDraft(){
    const target=input.current??panel.current
    target?.focus({preventScroll:true})
  }
  useEffect(()=>{
    if(open&&!busy)focusDraft()
  },[open,busy,incoming,imageDraft])
  useLayoutEffect(()=>()=>read.current?.abort(),[])
  useEffect(()=>{
    const ctl=new AbortController()
    const signal=ctl.signal
    let timer=0
    async function poll(){
      if(!document.hidden){
        const list=await Promise.allSettled(entries.map(async c=>{
          return {...await readRoute(c.id,signal),id:c.id,name:c.name}
        }))
        if(signal.aborted)return
        setFailed(list.some(r=>r.status==='rejected'))
        const live=list.flatMap(r=>r.status==='fulfilled'?[r.value]:[])
        setRoutes(live)
        select(key=>live.some(r=>r.peers.some(p=>r.id+'/'+r.device+'/'+p.id===key))?key:'')
      }
      if(!signal.aborted)timer=window.setTimeout(poll,open?2400:8000)
    }
    void poll()
    const wake=()=>{
      if(document.hidden){ctl.abort();setRoutes([])}
      else refresh(n=>n+1)
    }
    document.addEventListener('visibilitychange',wake)
    window.addEventListener('focus',wake)
    return ()=>{
      ctl.abort();clearTimeout(timer)
      document.removeEventListener('visibilitychange',wake)
      window.removeEventListener('focus',wake)
    }
  },[entries,version,open])
  useEffect(()=>{
    if(!incoming)return
    const timer=window.setTimeout(()=>{take(undefined);setError(Error('relay_expired'))},Math.max(0,incoming.expires-Date.now()))
    return ()=>clearTimeout(timer)
  },[incoming])
  const count=routes.reduce((n,r)=>n+r.pending.length,0)
  const options=routes.flatMap(route=>route.peers.map(peer=>({route,peer,key:route.id+'/'+route.device+'/'+peer.id})))
  const selected=options.find(p=>p.key===selection)
  function close(){
    cancelRead()
    setOpen(false);select('');stage('');take(undefined);setError(undefined)
  }
  async function run(work:(signal:AbortSignal)=>Promise<void>){
    const signal=life.current
    if(!signal||signal.aborted||pending.current)return
    cancelRead()
    pending.current=true
    setBusy(true);setError(undefined)
    try{await work(signal)}
    catch(err){if(!signal.aborted)setError(err)}
    finally{
      pending.current=false
      if(!signal.aborted){setBusy(false);refresh(n=>n+1)}
    }
  }
  // Reading the system clipboard may wait indefinitely on a permission
  // sheet. Keep it independent of sending, receiving and closing the dialog.
  function cancelRead(){
    read.current?.abort()
    read.current=null
    setReading(undefined)
  }
  function clear(){
    cancelRead()
    stage('')
    setError(undefined)
    focusDraft()
  }
  async function prepare(data?:DataTransfer){
    if(pending.current||life.current?.aborted)return
    // A paste may start on a button that becomes disabled or disappears.
    // Move focus before that transition, even for a same-kind replacement.
    focusDraft()
    cancelRead()
    const ctl=read.current=new AbortController()
    const {signal}=ctl
    setReading(data?'paste':'read')
    const failure=data?'relay_invalid':'relay_clipboard'
    setError(undefined)
    const timeout=window.setTimeout(()=>{
      cancelRead()
      setError(Error(failure))
      focusDraft()
    },8000)
    signal.addEventListener('abort',()=>clearTimeout(timeout),{once:true})
    try{
      const clip=await (data?fromPaste(data,signal):readClipboard(signal))
      if(signal.aborted)return
      const value=await contents(clip).catch(()=>{throw Error('relay_invalid')})
      if(!signal.aborted)stage(typeof value==='string'?value:{clip,value})
    }catch(err){
      if(!signal.aborted){
        setError(err instanceof Error&&['relay_large','relay_invalid'].includes(err.message)?err:Error(failure))
        focusDraft()
      }
    }finally{
      if(!signal.aborted)cancelRead()
    }
  }
  function edit(text:string){
    cancelRead()
    if(!textFits(text)){setError(Error('relay_large'));return}
    setError(undefined)
    stage(text)
  }
  function send(){
    if(!selected||!outgoing||read.current)return
    const {route,peer}=selected
    void run(async signal=>{
      const clip=typeof outgoing==='string'?packText(outgoing):outgoing.clip
      const target=client(route.id)
      const live=await readRoute(route.id,signal)
      const current=live.peers.find(p=>p.id===peer.id)
      if(live.device!==route.device||!current)throw Error('relay_unavailable')
      await target.relay('send',{device:route.device,peer:peer.id,...clip},signal)
      if(!signal.aborted){close();notify(t('Delivered to ','已送达 ')+current.name)}
    })
  }
  function receive(route:Route,offer:Offer,dismiss=false){
    void run(async signal=>{
      const clip=await client(route.id).relay<Clip>(dismiss?'dismiss':'take',{device:route.device,id:offer.id},signal)
      if(dismiss||signal.aborted)return
      const value=await contents(clip).catch(()=>{throw Error('relay_invalid')})
      if(offer.expires<=Date.now())throw Error('relay_expired')
      if(!signal.aborted)take({value,expires:offer.expires})
    })
  }
  function copy(){
    if(!incoming||incoming.expires<=Date.now()){take(undefined);setError(Error('relay_expired'));return}
    void run(async signal=>{
      try{await writeClipboard(incoming.value)}catch{throw Error('relay_copy')}
      if(!signal.aborted){take(undefined);notify(t('Copied','已复制'));close()}
    })
  }
  // Removing or disabling a focused button can return focus to the page.
  // Only the sole open dialog can own a page-level paste.
  useEffect(()=>{
    if(!open||incoming||busy)return
    const dialog=panel.current?.closest<HTMLDialogElement>('dialog[open]')
    if(!dialog)return
    function paste(e:ClipboardEvent){
      if(e.defaultPrevented||!e.clipboardData||document.hidden||pending.current||!dialog?.open)return
      const target=e.target
      if(!dialog.contains(target as Node)){
        if(target!==document&&target!==document.body&&target!==document.documentElement)return
        if(document.querySelectorAll('dialog[open]').length!==1)return
      }
      e.stopPropagation()
      const data=e.clipboardData
      // Preserve the native selection, undo and caret when editing text.
      if(target===input.current&&data.types.includes('text/plain')&&!data.files.length&&
        !Array.from(data.items).some(item=>item.kind==='file')){
        cancelRead()
        return
      }
      e.preventDefault()
      void prepare(data)
    }
    document.addEventListener('paste',paste)
    return ()=>document.removeEventListener('paste',paste)
  })
  const warning=error?<p role="alert">{describe(error,t)}</p>:null
  const title=t('Clipboard relay','剪贴板接力')
  const shortcut=document.documentElement.classList.contains('mac')||navigator.platform.startsWith('Mac')?'⌘V':'Ctrl+V'
  const hint=t('Paste text or a PNG here','在这里粘贴文字或 PNG 图片')
  return <>
    <button className="relay-link" title={title} aria-label={title} onClick={()=>{setRoutes([]);setOpen(true)}}><Icon name="relay" size={21}/>
      {!!count&&<span>{count}</span>}</button>
    {open&&createPortal(<Modal title={title} close={()=>{if(!pending.current)close()}}>
      <div className="relay" ref={panel} tabIndex={-1} aria-busy={busy}>
        {failed&&<p role="alert">{t('Some devices could not be checked.','部分设备状态暂时无法获取。')}</p>}
        {incoming?<><ClipPreview value={incoming.value}/><button className="button primary" onClick={copy} disabled={busy}>
          <Icon name="copy"/>{t('Copy to clipboard','复制到剪贴板')}</button></>:<>
          {count>0&&<section><h3>{t('Received','待接收')}</h3>
            {routes.map(r=>r.pending.map(o=><div className="offer" key={r.id+o.id}>
              <span><bdi>{o.name}</bdi><small>{r.name||t('My devices','我的设备')} · {o.kind==='text'?t('Text','文字'):'PNG'} · {bytes(o.size)}</small></span>
              <button className="button secondary" onClick={()=>receive(r,o)} disabled={busy}>{t('Receive','接收')}</button>
              <button className="icon" title={t('Dismiss','忽略')} disabled={busy} onClick={()=>receive(r,o,true)}><Icon name="close"/></button>
            </div>))}
          </section>}
          <div className="relay-source">
            <div className="relay-source-bar">
              <strong>{t('Content','接力内容')}</strong>
              {outgoing?<button type="button" disabled={busy} onClick={clear}>{t('Clear','清空')}</button>:
                <button type="button" className="relay-read" disabled={busy||!!reading} onClick={()=>void prepare()}>
                  <Icon name="copy" size={16}/>{reading==='paste'?t('Preparing…','正在准备…'):reading?t('Reading…','正在读取…'):t('Read clipboard','读取剪贴板')}
                </button>}
            </div>
            {typeof outgoing==='string'?<textarea aria-label={hint} placeholder={hint+'  '+shortcut}
              ref={input} disabled={busy} rows={3} value={outgoing} dir="auto" spellCheck={false} autoComplete="off"
              onChange={e=>edit(e.target.value)}/>:<ClipPreview value={outgoing.value}/>}
            {reading==='read'&&<small role="status">{t('You can also paste now with ','也可以直接按 ')+shortcut+t('.',' 粘贴。')}</small>}
          </div>
          {warning}
          <h3>{t('Send to','发送到')}</h3>
          <div className="relay-targets">
            {options.map(({peer,route,key})=><button key={key} disabled={busy} aria-pressed={key===selection} onClick={()=>{select(key);if(!outgoing)focusDraft()}}>
              <Icon name="desktop"/><span><bdi>{peer.name}</bdi><small>{route.name||t('My devices','我的设备')} · {peer.id.slice(0,10)}</small></span>
              {key===selection&&<Icon name="check"/>}
            </button>)}
          </div>
          {!options.length&&<p>{t('No compatible devices connected.','暂时没有已连接且支持接力的设备。')}</p>}
          <footer><small>{t('Expires in 1 minute · No chat history','1 分钟后过期 · 不写入聊天记录')}</small>
            <button className="button primary" disabled={!selected||!outgoing||busy||!!reading} onClick={send}>{t('Send once','发送一次')}</button></footer>
        </>}
        {incoming&&warning}
      </div>
    </Modal>,document.body)}
  </>
}
