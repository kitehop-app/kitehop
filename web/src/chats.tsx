import {createContext,useCallback,useContext,useEffect,useMemo,useRef,useState,type ReactNode} from 'react'
import {canEndChat,client,content,endChat,listChats,supportsChats,type Chat,type ChatAction,type Message,type Status} from './api'
import {Icon} from './art'
import {Modal} from './dialog'
import {describe,useT} from './language'
import {ClientContext,useLifetime} from './live'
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
  confirmEnd:(choice:Choice)=>void
}
type Choice={chat:Chat,action:ChatAction}
const ChatContext=createContext<Directory|null>(null)
export const useChats=()=>useContext(ChatContext)!
export function ChatWindow({children}:{children:ReactNode}){
  const t=useT()
  const [entries,update]=useState<Chat[]>()
  const [error,setError]=useState<unknown>()
  const [selected,select]=useState('')
  const [choice,confirmEnd]=useState<Choice>()
  const [cleanup,pendingCleanup]=useState(false)
  const [destination,target]=useState<Directory['destination']>()
  const [attempt,retry]=useState(0)
  const [drafts]=useState(()=>new Map<string,{text:string,file?:File}>())
  const requests=useRef<AbortController|null>(null)
  const enabled=useRef<boolean|undefined>(undefined)
  const refresh=useCallback((resume?:Chat)=>{
    requests.current?.abort()
    const ctl=requests.current=new AbortController()
    const {signal}=ctl
    async function read(){
      const supported=enabled.current??await supportsChats(signal)
      if(signal.aborted)return
      enabled.current=supported
      const list=supported?await listChats(signal):[]
      if(signal.aborted)return
      const active=new Set(list.filter(c=>!c.dissolved).map(c=>c.id+'/'+c.device))
      if(supported)for(const key of drafts.keys())if(!active.has(key))drafts.delete(key)
      update(old=>JSON.stringify(old)===JSON.stringify(list)?old:list)
      setError(undefined)
      // The deleted-chat page has no live subscription. Bind a click to
      // the fresh catalog before mounting any editor or history actions.
      if(resume&&list.some(c=>c.id===resume.id&&c.device===resume.device)){
        pendingCleanup(false)
        target(undefined)
        select(resume.id)
      }
    }
    void read().catch(err=>{if(!signal.aborted)setError(err)})
  },[drafts])
  useEffect(()=>{refresh();return ()=>requests.current?.abort()},[refresh,attempt])
  const current=entries?.find(c=>selected?c.id===selected:c.primary)
  const id=current?.id||''
  const switchTo=(id:string,created?:Chat)=>{
    pendingCleanup(false)
    if(created?.id===id)update(old=>old?.some(c=>c.id===id)?old.map(c=>c.id===id?created:c):[...(old||[]),created])
    target(undefined)
    select(id)
  }
  function locate(chat:Chat,message:string){
    select(chat.id)
    target({device:chat.device,message})
  }
  function completed({chat,action}:Choice,cleanup:boolean){
    drafts.delete(chat.id+'/'+chat.device)
    target(undefined)
    pendingCleanup(cleanup)
    confirmEnd(undefined)
    update(old=>old?.flatMap(c=>{
      if(chat.id!==c.id||chat.device!==c.device)return [c]
      return action==='leave'?[]:[{...c,dissolved:true,can_dissolve:false}]
    }))
    refresh()
  }
  const api=useMemo(()=>client(id),[id])
  if(!entries)return <div className="center boot">{error?<><p role="alert">{describe(error,t)}</p>
    <button className="button" onClick={()=>retry(n=>n+1)}>{t('Retry','重试')}</button></>:'KiteHop'}</div>
  return <ChatContext.Provider value={{current,entries,refresh,switchTo,drafts,locate,destination,confirmEnd,arrived:()=>target(undefined)}}>
    {/* Never install a different recipient under a deleted chat's composer. */}
    {selected&&!current?<section className="center deleted-chat">
      <Icon name="message" size={30}/>
      <h2>{t('Chat removed from this computer','聊天已从本机删除')}</h2>
      {cleanup&&<p role="status">{t('Disk cleanup pending.','磁盘空间待释放。')}</p>}
      <p>{t('Choose another chat to continue.','请选择其他聊天。')}</p>
      {!!error&&<p role="alert">{describe(error,t)}</p>}
      <div className="chat-actions">{entries.map(c=><button key={c.id} onClick={()=>refresh(c)}>
        <ChatIcon icon={c.icon} primary={c.primary}/><bdi>{chatName(c,t,entries)}</bdi><Icon name="next"/>
      </button>)}</div>
    </section>:<ClientContext.Provider key={id+(current?.dissolved?'/local':'')} value={api}>{children}</ClientContext.Provider>}
    {/* The catalog event can retire the active feed before the POST responds. */}
    {choice&&<EndChat choice={choice} close={()=>confirmEnd(undefined)} done={completed}/>}
  </ChatContext.Provider>
}

export function endLabel({chat,action}:Choice,t:Translate) {
  return chat.dissolved?t('Delete from this computer','从本机删除'):
    action==='leave'?t('Leave and delete','退出并删除'):t('Dissolve chat','解散群聊')
}

function EndChat({choice,close,done}:{choice:Choice,close:()=>void,done:(choice:Choice,cleanup:boolean)=>void}) {
  const {current,entries,refresh}=useChats()
  const {chat,action}=choice
  const t=useT()
  const life=useLifetime()
  const [busy,setBusy]=useState(false)
  const [error,fail]=useState<unknown>()
  const valid=current?.id===chat.id&&current.device===chat.device&&current.name===chat.name&&
    !!current.dissolved===!!chat.dissolved&&canEndChat(current,action)
  async function submit(){
    const signal=life.current
    if(busy||!valid||!signal||signal.aborted)return
    setBusy(true)
    fail(undefined)
    try {
      const cleanup=await endChat(chat,action,signal)
      if(!signal.aborted)done(choice,cleanup)
    } catch(err) {
      if(!signal.aborted){fail(err);setBusy(false);refresh()}
    }
  }
  const label=endLabel(choice,t)
  const stale=t('This chat has changed. Check its details and try again.','聊天状态已变化，请核对后重试。')
  const problem=error instanceof Error&&error.message==='busy'?t('Another action is in progress. Try again shortly.','正在处理其他操作，请稍后重试。'):
    t('Couldn’t complete the action. Check the chat and try again.','操作未完成，请检查聊天状态后重试。')
  return <Modal title={label+t('?','？')} close={()=>{if(!busy)close()}}>
    <blockquote><bdi>{chatName(chat,t,entries)}</bdi></blockquote>
    {action==='dissolve'?<p>{t(
      'Each device stops syncing when it receives the notice. Messages and files already on that device stay there as read-only history. This can’t be undone.',
      '各设备收到解散通知后将停止收发和同步。已收到的消息和文件仅保留在各自本机，只能查看。解散后无法恢复。')}</p>:<p>
      {!chat.dissolved&&t('This computer will leave the chat. Other devices can keep chatting. ','这台电脑将退出聊天，其他设备可继续使用。')}
      {t('KiteHop will permanently delete its copy of the history and files on this computer. Files saved separately are kept.',
        'KiteHop 将永久删除这台电脑上的聊天记录和附件。已另存的文件会保留。')}</p>}
    {!busy&&(!valid||!!error)&&<p role="alert">{!valid?stale:problem}</p>}
    <footer><button className="button" disabled={busy} onClick={close}>{t('Cancel','取消')}</button>
      <button className="button destructive" disabled={busy||!valid} onClick={submit}>{label}</button></footer>
  </Modal>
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
        const draft=!selected&&!chat.dissolved&&drafts.get(chat.id+'/'+chat.device)
        const name=chatName(chat,t)
        const direct=live&&selected&&status?.id===chat.device
        const m=previewFor(chat)
        const author=m&&(direct?status?.devices.find(d=>d.id===m.author)?.name:chat.author_name)
        const sender=m&&(author||t('Device','设备')+' '+m.author.slice(0,8))
        const label=chatName(chat,t,entries)
        const preview=chat.dissolved?t('Dissolved · Read-only','已解散 · 本机只读'):draft?t('[Draft] ','[草稿] ')+(draft.text||draft.file?.name):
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
              {!chat.dissolved&&!draft&&sender&&<><bdi>{sender.replace(/\.local$/i,'')}</bdi> · </>}
              {!chat.dissolved&&m?.file&&!draft&&<Icon name="attach" size={14}/>}<bdi>{preview.slice(0,150)}</bdi>
            </span>
          </span>
        </button>
      })}
    </div>
  </section>
}
