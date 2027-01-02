import {Fragment,createContext,useLayoutEffect,useCallback,useContext,useEffect,useMemo,useRef,useState,type ReactNode} from 'react'
import {archiveChat,canEndChat,client,content,endChat,listChats,mergeDirectory,supportsChats,type Chat,type ChatAction,type Message,type Status} from './api'
import type {Draft} from './attachments'
import {ActionMenu,type MenuAnchor} from './ActionMenu'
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
  drafts:Map<string,Draft>
  confirmEnd:(choice:Choice)=>void
  move:(chat:Chat)=>void
  moving:boolean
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
  const [notice,announce]=useState('')
  const [moving,progress]=useState(false)
  const life=useLifetime()
  useEffect(()=>{
    if(!notice)return
    const timer=setTimeout(()=>announce(''),3200)
    return ()=>clearTimeout(timer)
  },[notice])
  const [attempt,retry]=useState(0)
  const [drafts]=useState(()=>new Map<string,Draft>())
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
      update(old=>mergeDirectory(old,list))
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
  // The selected conversation can change while a sidebar request is in flight.
  // Keep the write in this window and reload the catalog, never change recipients.
  async function move(chat:Chat){
    const signal=life.current
    if(moving||choice||!signal||signal.aborted||!entries?.some(row=>sameChat(row,chat)))return
    progress(true)
    announce('')
    try{
      await archiveChat(chat,signal)
      if(signal.aborted)return
      // A newer directory from another window wins over a late reply.
      update(old=>old?.map(c=>c===chat?{...c,hidden:!chat.hidden}:c))
      announce(chat.hidden?t('Moved back to Messages','已放回消息列表'):
        t('Moved to local archive','已移至本机存档'))
    }catch(err){
      if(!signal.aborted)announce(describe(err,t))
    }finally{
      if(!signal.aborted){progress(false);refresh()}
    }
  }
  function completed({chat,action}:Choice,cleanup:boolean){
    drafts.delete(chat.id+'/'+chat.device)
    if(selected===chat.id){
      target(undefined)
      pendingCleanup(cleanup)
    }else if(cleanup)announce(t('Disk cleanup pending.','磁盘空间待释放。'))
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
  return <ChatContext.Provider value={{current,entries,refresh,switchTo,drafts,locate,destination,confirmEnd,move,moving,arrived:()=>target(undefined)}}>
    {/* Never install a different recipient under a deleted chat's composer. */}
    {selected&&!current?<section className="center deleted-chat">
      <Icon name="message" size={30}/>
      <h2>{t('Device group removed from this computer','设备组已从本机删除')}</h2>
      {cleanup&&<p role="status">{t('Disk cleanup pending.','磁盘空间待释放。')}</p>}
      <p>{t('Choose another device group to continue.','请选择其他设备组。')}</p>
      {!!error&&<p role="alert">{describe(error,t)}</p>}
      <div className="chat-actions">{entries.filter(c=>!c.hidden).map(c=><button key={c.id} onClick={()=>refresh(c)}>
        <ChatIcon icon={c.icon} primary={c.primary}/><bdi>{chatName(c,t,entries)}</bdi><Icon name="next"/>
      </button>)}</div>
    </section>:<ClientContext.Provider key={id+(current?.dissolved?'/local':'')} value={api}>{children}</ClientContext.Provider>}
    {/* The catalog event can retire the active feed before the POST responds. */}
    {notice&&<div role="status" className="toast chat-notice">{notice}</div>}
    {choice&&<EndChat choice={choice} close={()=>confirmEnd(undefined)} done={completed}/>}
  </ChatContext.Provider>
}

export function endLabel({chat,action}:Choice,t:Translate) {
  return chat.dissolved?t('Delete from this computer','从本机删除'):
    action==='leave'?t('Leave and delete','退出并删除'):t('Dissolve device group','解散设备组')
}

function sameChat(row:Chat,chat:Chat){
  return row.id===chat.id&&row.device===chat.device&&row.name===chat.name&&
    !!row.dissolved===!!chat.dissolved&&!!row.hidden===!!chat.hidden
}

function EndChat({choice,close,done}:{choice:Choice,close:()=>void,done:(choice:Choice,cleanup:boolean)=>void}) {
  const {current,entries,refresh,moving}=useChats()
  const {chat,action}=choice
  const t=useT()
  const life=useLifetime()
  const [busy,setBusy]=useState(false)
  const [error,fail]=useState<unknown>()
  // Only a local read-only copy can be deleted without opening it first.
  const row=chat.dissolved&&action==='leave'?entries.find(c=>c.id===chat.id):current
  const valid=!moving&&!!row&&sameChat(row,chat)&&canEndChat(row,action)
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
  const stale=t('This device group has changed. Check its details and try again.','设备组状态已变化，请核对后重试。')
  const problem=error instanceof Error&&error.message==='busy'?t('Another action is in progress. Try again shortly.','正在处理其他操作，请稍后重试。'):
    t('Couldn’t complete the action. Check the device group and try again.','操作未完成，请检查设备组状态后重试。')
  return <Modal busy={busy} title={label+t('?','？')} close={()=>{if(!busy)close()}}>
    <blockquote><bdi>{chatName(chat,t,entries)}</bdi></blockquote>
    {action==='dissolve'?<p>{t(
      'Each device stops syncing when it receives the notice. Messages and files already on that device stay there as read-only history. This can’t be undone.',
      '各设备收到解散通知后将停止收发和同步。已收到的消息和文件仅保留在各自本机，只能查看。解散后无法恢复。')}</p>:<p>
      {!chat.dissolved&&t('This computer will leave the device group. Other devices can keep using it. ','这台电脑将退出设备组，其他设备可继续使用。')}
      {t('KiteHop will permanently delete its copy of the history and files on this computer. Files saved separately are kept.',
        'KiteHop 将永久删除此设备组在这台电脑上的消息记录和附件。已另存的文件会保留。')}</p>}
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
    chat:t('Speech bubble','对话气泡'),star:t('Star','星标'),heart:t('Heart','爱心'),folder:t('Folder','文件夹'),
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

type ChatMenu=MenuAnchor & {chat:Chat}

export function Sidebar({choose,menu,search,last,status,live,archive}:{archive:boolean,choose:(chat:Chat)=>void,menu:()=>void,search:()=>void,last?:Message,status?:Status,live:boolean}){
  const t=useT()
  const {entries,current,drafts,confirmEnd,move,moving}=useChats()
  const [popup,setPopup]=useState<ChatMenu>()
  const selectedRow=popup&&entries.find(c=>sameChat(c,popup.chat)&&canEndChat(c,'leave'))
  useLayoutEffect(()=>{
    if(popup&&(!selectedRow||!popup.origin.isConnected||moving||popup.origin.closest('[inert]')))setPopup(undefined)
  })
  function open(chat:Chat,origin:HTMLElement,point?:{clientX:number,clientY:number}){
    if(moving||!chat.dissolved||!canEndChat(chat,'leave'))return
    const rect=origin.getBoundingClientRect()
    const mouse=point&&(point.clientX||point.clientY)
    setPopup({chat,origin,x:mouse?point.clientX:rect.left+rect.width/2,y:mouse?point.clientY:rect.bottom})
  }
  function act(action?:'move'|'delete'){
    setPopup(undefined)
    if(!popup||!selectedRow||!popup.origin.isConnected||popup.origin.closest('[inert]'))return
    popup.origin.focus({preventScroll:true})
    if(action==='move')move(selectedRow)
    if(action==='delete')confirmEnd({chat:selectedRow,action:'leave'})
  }
  const previewFor=(chat:Chat)=>{
    if(chat.id!==current?.id)return chat.last_message
    if(status&&status.id!==chat.device)return
    return live?last:chat.last_message
  }
  const sorted=entries.slice().sort((a,b)=>Number(b.primary)-Number(a.primary)||(previewFor(b)?.time_ms||0)-(previewFor(a)?.time_ms||0))
  const saved=archive?sorted.filter(c=>c.hidden):[]
  const messages=sorted.filter(c=>!c.hidden)
  const shortcut=document.documentElement.classList.contains('mac')||
    !document.documentElement.classList.contains('windows')&&navigator.platform.startsWith('Mac')?'⌘K':'Ctrl K'
  return <section className="sidebar" aria-label={t('Device groups','设备组')}>
    <div className="sidebar-head">
      <h2>{t('Messages','消息')}</h2>
      <button className="icon" aria-haspopup="dialog" title={t('New device group or invite','创建设备组或邀请设备')} onClick={menu}><Icon name="plus" size={21}/></button>
    </div>
    <button className="find-all" title={t('Search message history','搜索消息记录')} onClick={search}>
      <Icon name="search" size={16}/><span>{t('Search messages','搜索消息记录')}</span>
      <kbd>{shortcut}</kbd>
    </button>
    <div className="chat-list">
      {saved.length>0&&<h3 className="chat-group">{t('Local archive','本机存档')}</h3>}
      {[...saved,...messages].map(chat=>{
        const selected=chat.id===current?.id
        const actions=!!chat.dissolved&&canEndChat(chat,'leave')
        const draft=!selected&&!chat.dissolved&&drafts.get(chat.id+'/'+chat.device)
        const name=chatName(chat,t)
        const direct=live&&selected&&status?.id===chat.device
        const m=previewFor(chat)
        const author=m&&(direct?status?.devices.find(d=>d.id===m.author)?.name:chat.author_name)
        const sender=m&&(author||t('Device','设备')+' '+m.author.slice(0,8))
        const label=chatName(chat,t,entries)
        const preview=chat.dissolved?t('Dissolved · Read-only','已解散 · 本机只读'):draft?t('[Draft] ','[草稿] ')+(draft.text||
          (draft.files.length>1?t(draft.files.length+' files',draft.files.length+' 个文件'):draft.files[0]?.name)):
          m?content(m,t('Attachment','附件')):chat.incoming?t('Joining…','正在加入…'):chat.pending?t('Resume pairing','继续配对'):
          !chat.grouped?t('Not paired','尚未配对'):t('No messages yet','暂无消息')
        const row=<button className={chat.primary?'pinned':undefined} aria-current={selected?'page':undefined} onClick={()=>choose(chat)}
          title={label} aria-haspopup={actions?'menu':undefined}
          onKeyDown={e=>{
            if(actions&&(e.key==='ContextMenu'||(e.shiftKey&&e.key==='F10'))){
              e.preventDefault()
              open(chat,e.currentTarget)
            }
          }}
          onContextMenu={actions?e=>{e.preventDefault();open(chat,e.currentTarget,e)}:undefined}>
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
        return <Fragment key={chat.id}>
          {!!saved.length&&chat===messages[0]&&<h3 className="chat-group">{t('Messages','消息')}</h3>}
          {actions?<div className="closed-chat">
            {row}
            <button className="chat-more" title={t('Device group actions','设备组操作')} aria-label={t('Device group actions','设备组操作')+' · '+label}
              aria-haspopup="menu" aria-expanded={popup?.chat.id===chat.id} disabled={moving}
              onClick={e=>popup?.chat.id===chat.id?act():open(chat,e.currentTarget)}
              onContextMenu={e=>{e.preventDefault();open(chat,e.currentTarget,e)}}>
              <Icon name="more" size={18}/>
            </button>
          </div>:row}
        </Fragment>
      })}
    </div>
    {popup&&selectedRow&&<ActionMenu selection={popup} label={t('Device group actions','设备组操作')} close={setPopup} cancel={()=>act()}>
      <button role="menuitem" tabIndex={-1} onClick={()=>act('move')}>
        <Icon name={selectedRow.hidden?'message':'archive'} size={16}/>
        {selectedRow.hidden?t('Move back to Messages','放回消息列表'):t('Move to local archive','移至本机存档')}
      </button>
      <div role="separator"/>
      <button role="menuitem" tabIndex={-1} className="danger" onClick={()=>act('delete')}>
        <Icon name="trash" size={16}/>{endLabel({chat:selectedRow,action:'leave'},t)}
      </button>
    </ActionMenu>}
  </section>
}
