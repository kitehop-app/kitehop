import {createContext,useCallback,useContext,useEffect,useMemo,useRef,useState,type ReactNode} from 'react'
import {client,content,listChats,supportsChats,type Chat,type Message,type Status} from './api'
import {Icon} from './art'
import {describe,useT} from './language'
import {ClientContext} from './live'
import {localDate} from './formats'

interface Directory {
  entries:Chat[]
  current?:Chat
  refresh:()=>void
  switchTo:(id:string,created?:Chat)=>void
  destination?:{message:string,device:string}
  locate:(chat:Chat,message:string)=>void
  arrived:()=>void
  drafts:Map<string,{text:string,file?:File}>
}
const ChatContext=createContext<Directory|null>(null)
export const useChats=()=>useContext(ChatContext)!
export function ChatWindow({children}:{children:ReactNode}){
  const t=useT()
  const [entries,update]=useState<Chat[]>()
  const [error,setError]=useState<unknown>()
  const [selected,select]=useState('')
  const [destination,target]=useState<Directory['destination']>()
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
      update(old=>JSON.stringify(old)===JSON.stringify(list)?old:list)
      setError(undefined)
    }
    void read().catch(err=>{if(!signal.aborted)setError(err)})
  },[drafts])
  useEffect(()=>{refresh();return ()=>requests.current?.abort()},[refresh,attempt])
  const current=entries?.find(c=>c.id===selected)??entries?.find(c=>c.primary)
  const id=current?.id||''
  const switchTo=(id:string,created?:Chat)=>{
    if(created?.id===id)update(old=>old?.some(c=>c.id===id)?old.map(c=>c.id===id?created:c):[...(old||[]),created])
    target(undefined)
    select(id)
  }
  function locate(chat:Chat,message:string){
    select(chat.id)
    target({device:chat.device,message})
  }
  const api=useMemo(()=>client(id),[id])
  if(!entries)return <div className="center boot">{error?<><p role="alert">{describe(error,t)}</p>
    <button className="button" onClick={()=>retry(n=>n+1)}>{t('Retry','重试')}</button></>:'KiteHop'}</div>
  return <ChatContext.Provider value={{current,entries,refresh,switchTo,drafts,locate,destination,arrived:()=>target(undefined)}}>
    <ClientContext.Provider key={id} value={api}>{children}</ClientContext.Provider>
  </ChatContext.Provider>
}

type Translate=ReturnType<typeof useT>
export function chatName(chat:Chat,t:Translate,entries?:Chat[]){
  const title=(c:Chat)=>c.primary?t('All devices','所有设备'):c.name
  const name=title(chat)
  const repeated=entries?.some(c=>c.id!==chat.id&&title(c)===name)
  return repeated?name+' · '+chat.id.slice(0,8):name
}

export function iconLabels(t:Translate){
  return {
    home:t('Home','家'),briefcase:t('Work','工作'),school:t('School','学校'),
    chat:t('Chat','聊天'),star:t('Star','星标'),heart:t('Heart','爱心'),folder:t('Folder','文件夹'),
    travel:t('Travel','旅行'),camera:t('Camera','相机'),game:t('Games','游戏'),music:t('Music','音乐'),
    coffee:t('Coffee','咖啡'),book:t('Book','图书'),rocket:t('Rocket','火箭'),
  }
}
type Glyph=keyof ReturnType<typeof iconLabels>
export function ChatIcon({icon,primary}:{icon?:string,primary?:boolean}){
  const labels=iconLabels(useT())
  const glyph=icon&&Object.hasOwn(labels,icon)?icon as Glyph:'chat'
  return <span className={'chat-icon '+(primary?'all':glyph)}>
    <Icon name={primary?'devices':glyph==='chat'?'message':glyph} size={23}/></span>
}

function when(ms:number,t:Translate){
  const now=new Date()
  const date=new Date(ms)
  const locale=t('en-GB','zh-CN')
  if(localDate(ms)===localDate(now.getTime()))return date.toLocaleTimeString(locale,{hour:'2-digit',minute:'2-digit'})
  now.setDate(now.getDate()-1)
  if(localDate(ms)===localDate(now.getTime()))return t('Yesterday','昨天')
  return date.toLocaleDateString(locale,{month:'short',day:'numeric'})
}

export function Sidebar({choose,menu,search,last,status,live}:{choose:(chat:Chat)=>void,menu:()=>void,search:()=>void,last?:Message,status?:Status,live:boolean}){
  const t=useT()
  const {entries,current,drafts}=useChats()
  const previewFor=(chat:Chat)=>{
    if(chat.id!==current?.id)return chat.last_message
    if(status&&status.id!==chat.device)return
    return live?last:chat.last_message
  }
  const sorted=entries.slice().sort((a,b)=>Number(b.primary)-Number(a.primary)||(previewFor(b)?.time_ms||0)-(previewFor(a)?.time_ms||0))
  const shortcut=document.documentElement.classList.contains('mac')||
    !document.documentElement.classList.contains('windows')&&navigator.platform.startsWith('Mac')?'⌘K':'Ctrl K'
  return <section className="sidebar" aria-label={t('Chats','聊天')}>
    <div className="sidebar-head">
      <h2>{t('Messages','消息')}</h2>
      <button className="icon" aria-haspopup="dialog" title={t('New chat or invite','新建聊天或邀请设备')} onClick={menu}><Icon name="plus" size={21}/></button>
    </div>
    <button className="find-all" title={t('Search all chats','搜索聊天记录')} onClick={search}>
      <Icon name="search" size={16}/><span>{t('Search all chats','搜索聊天记录')}</span>
      <kbd>{shortcut}</kbd>
    </button>
    <div className="chat-list">
      {sorted.map(chat=>{
        const selected=chat.id===current?.id
        const draft=!selected&&drafts.get(chat.id+'/'+chat.device)
        const name=chatName(chat,t)
        const direct=live&&selected&&status?.id===chat.device
        const m=previewFor(chat)
        const author=m&&(direct?status?.devices.find(d=>d.id===m.author)?.name:chat.author_name)
        const sender=m&&(author||t('Device','设备')+' '+m.author.slice(0,8))
        const label=chatName(chat,t,entries)
        const preview=draft?t('[Draft] ','[草稿] ')+(draft.text||draft.file?.name):
          m?content(m,t('Attachment','附件')):chat.incoming?t('Joining…','正在加入…'):chat.pending?t('Resume pairing','继续配对'):
          !chat.grouped?t('Not paired','尚未配对'):t('No messages yet','暂无消息')
        return <button key={chat.id} className={chat.primary?'pinned':undefined} aria-current={selected?'page':undefined} onClick={()=>choose(chat)}
          title={label}>
          <ChatIcon icon={chat.icon} primary={chat.primary}/>
          <span className="summary">
            <span className="chat-line"><bdi>{name}</bdi>{label!==name&&<small>{chat.id.slice(0,6)}</small>}
              {chat.primary&&<Icon name="pin" size={13}/>}
              {m&&<time>{when(m.time_ms,t)}</time>}</span>
            <span className="snippet">
              {!draft&&sender&&<><bdi>{sender.replace(/\.local$/i,'')}</bdi> · </>}
              {m?.file&&!draft&&<Icon name="attach" size={14}/>}<bdi>{preview.slice(0,150)}</bdi>
            </span>
          </span>
        </button>
      })}
    </div>
  </section>
}
