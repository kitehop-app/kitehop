import {createContext,useCallback,useContext,useEffect,useMemo,useRef,useState,type ReactNode} from 'react'
import {action,client,isChat,listChats,remove,supportsChats,type Chat} from './api'
import {Icon} from './art'
import {Modal} from './dialog'
import {describe,useT} from './language'
import {ClientContext,useLifetime} from './live'
import './chats.css'

interface Directory {
  entries:Chat[]
  current?:Chat
  refresh:()=>void
  switchTo:(id:string,created?:Chat)=>void
  drafts:Map<string,{text:string,file?:File}>
}
const ChatContext=createContext<Directory|null>(null)
export const useChats=()=>useContext(ChatContext)!
export function ChatWindow({children}:{children:ReactNode}){
  const t=useT()
  const [entries,update]=useState<Chat[]>()
  const [error,setError]=useState<unknown>()
  const [selected,select]=useState('')
  const [attempt,retry]=useState(0)
  const [drafts]=useState(()=>new Map<string,{text:string,file?:File}>())
  const requests=useRef<AbortController|null>(null)
  const enabled=useRef<boolean|undefined>(undefined)
  const refresh=useCallback(()=>{
    requests.current?.abort()
    const ctl=requests.current=new AbortController()
    const {signal}=ctl
    async function read(){
      const supported=enabled.current??await supportsChats(signal)
      if(signal.aborted)return
      enabled.current=supported
      const list=supported?await listChats(signal):[]
      if(signal.aborted)return
      const active=new Set(list.map(c=>c.id+'/'+c.device))
      if(supported)for(const key of drafts.keys())if(!active.has(key))drafts.delete(key)
      update(list)
      setError(undefined)
    }
    void read().catch(err=>{if(!signal.aborted)setError(err)})
  },[drafts])
  useEffect(()=>{refresh();return ()=>requests.current?.abort()},[refresh,attempt])
  const current=entries?.find(c=>c.id===selected)??entries?.find(c=>c.primary)
  const id=current?.id||''
  const switchTo=(id:string,created?:Chat)=>{
    if(created?.id===id)update(old=>old?.some(c=>c.id===id)?old.map(c=>c.id===id?created:c):[...(old||[]),created])
    select(id)
  }
  const api=useMemo(()=>client(id),[id])
  if(!entries)return <div className="center boot">{error?<><p role="alert">{describe(error,t)}</p>
    <button className="button" onClick={()=>retry(n=>n+1)}>{t('Retry','重试')}</button></>:'KiteHop'}</div>
  return <ChatContext.Provider value={{current,entries,refresh,switchTo,drafts}}>
    <ClientContext.Provider key={id} value={api}>{children}</ClientContext.Provider>
  </ChatContext.Provider>
}

type Mode='choose'|'new'|'join'|'rename'|'discard'
export function ChatSwitcher({closeDrawer,page}:{closeDrawer:()=>void,page?:string}){
  const t=useT()
  const {entries,current,refresh,switchTo}=useChats()
  const [mode,setMode]=useState<Mode>()
  const [name,setName]=useState('')
  const [error,setError]=useState<unknown>()
  const [busy,setBusy]=useState(false)
  const life=useLifetime()
  if(!current)return null
  const label=(chat:Chat)=>chat.name||t('My devices','我的设备')
  const display=label(current)
  function show(next?:Mode){
    setMode(next)
    setError(undefined)
    setName(next==='rename'?display:'')
  }
  const titles={choose:t('Chats','聊天'),new:t('New chat','新建聊天'),join:t('Join a chat','加入聊天'),
    rename:t('Rename chat','重命名聊天'),discard:t('Discard empty chat','移除空聊天')}
  async function save(){
    const signal=life.current
    if (!current||!signal||signal.aborted||busy||!mode||mode==='choose')return
    setBusy(true);setError(undefined)
    try{
      if(mode==='discard'){
        await remove('chats/'+current.id,signal)
        if(!signal.aborted)switchTo('')
      }
      else {
        const result=await action(mode==='rename'?'chats/'+current.id+'/name':'chats',signal,
          mode==='rename'?{name:name.trim()}:{name:name.trim(),join:mode==='join'})
        if (!isChat(result))throw Error('service')
        if(!signal.aborted)switchTo(result.id,result)
      }
      if(!signal.aborted){refresh();show();closeDrawer()}
    }catch(err){if(!signal.aborted)setError(err)}
    finally{if(!signal.aborted)setBusy(false)}
  }
  return <>
    <h1 className="current-chat"><button className="switch-chat" aria-label={display+' · '+t('Switch chats','切换聊天')} onClick={()=>{refresh();show('choose')}}>
      <bdi title={display}>{display}</bdi><Icon name="caret" size={15}/>
    </button>{page&&<span>{page}</span>}</h1>
    {mode&&<Modal title={titles[mode]} close={()=>{if(!busy)show()}}>
      {mode==='choose'?<>
        <div className="chat-list">{entries.map(c=><button key={c.id} aria-pressed={c.id===current.id}
          onClick={()=>{switchTo(c.id);show();closeDrawer()}}>
          <span className="chat-letter">{Array.from(label(c))[0]}</span>
          <span><bdi>{label(c)}</bdi><small>{!c.grouped?t('Not paired · ','尚未配对 · '):''}{c.id.slice(0,8)}</small></span>
          {c.id===current.id&&<Icon name="check" size={17}/>}
        </button>)}</div>
        <div className="chat-actions">
          <button onClick={()=>show('new')}><Icon name="plus"/>{titles.new}</button>
          <button onClick={()=>show('join')}><Icon name="link"/>{titles.join}</button>
          <button onClick={()=>show('rename')}><Icon name="edit"/>{titles.rename}</button>
          {!current.primary&&!current.grouped&&!current.pending&&<button className="danger" onClick={()=>show('discard')}><Icon name="trash"/>{titles.discard}</button>}
        </div>
      </>:<form onSubmit={e=>{e.preventDefault();void save()}}>
        {mode==='discard'?<blockquote><bdi>{display}</bdi></blockquote>:<>
          <label>{t('Name on this computer','在这台电脑上显示的名称')}
            <input autoFocus autoComplete="off" placeholder={t('For example, Home','例如，家里的设备')} value={name}
              onChange={e=>setName(e.target.value)} required/>
          </label>
          {mode==='join'?<p>{t('Next, pair with a device that has this chat. Your other chats stay separate.','下一步与已有这个聊天的设备配对。其他聊天不会受影响。')}</p>:
            mode==='new'?<p>{t('Only devices you add here can receive these messages and files.','只有在这个聊天里添加的设备才会收到这里的消息和文件。')}</p>:null}
        </>}
        {!!error&&<p role="alert">{describe(error,t)}</p>}
        <footer>
          <button type="button" className="button" disabled={busy} onClick={()=>show('choose')}>{t('Back','返回')}</button>
          <button className={'button '+(mode==='discard'?'destructive':'primary')} disabled={busy||(mode!=='discard'&&!name.trim())}>
            {mode==='join'?t('Continue','继续'):mode==='rename'?t('Save','保存'):titles[mode]}</button>
        </footer>
      </form>}
    </Modal>}
  </>
}
